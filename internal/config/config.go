// Package config loads the agent configuration from YAML resources.
//
// A configuration is a set of documents, each with an apiVersion, a kind and
// a spec, read from a file or from the YAML files of a directory. Every
// feature has its own kind and a feature whose kind is absent is disabled.
// Secret values are never part of the configuration: a resource names a
// secret, which the container runtime mounts as a file under SecretDir.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

const (
	// APIVersion is the only apiVersion that documents may use.
	APIVersion = "elwatch/v1alpha1"

	// DefaultPath is the configuration directory used when none is given.
	DefaultPath = "/etc/elwatch"

	// SecretDir is the directory where secrets named by the configuration
	// are mounted.
	SecretDir = "/run/elwatch/secrets"
)

const (
	kindAgent               = "Agent"
	kindDiscordNotifier     = "DiscordNotifier"
	kindHeartbeat           = "Heartbeat"
	kindSSHLoginAlert       = "SSHLoginAlert"
	kindSecurityUpdateAlert = "SecurityUpdateAlert"
	kindUnitFailureAlert    = "UnitFailureAlert"
)

const (
	defaultLogLevel        = "info"
	defaultJournalDir      = "/var/log/journal"
	defaultStateDir        = "/var/lib/elwatch"
	defaultWebhookSecret   = "elwatch-discord-webhook"
	defaultHeartbeatSecret = "elwatch-heartbeat-url"
	maxSecretFileSize      = 4 << 10
	maxConfigFileSize      = 64 << 10
	maxSecretNameLen       = 253
)

// Config is the agent configuration.
type Config struct {
	JournalDir string
	StateDir   string
	LogLevel   slog.Level

	// DiscordWebhookFile is the path of the file holding the webhook URL. The
	// URL itself is never part of the configuration so that it cannot leak
	// through logging of the Config.
	DiscordWebhookFile string

	// HeartbeatURLFile is the path of the file holding the Healthchecks.io
	// ping URL, which is a secret like the webhook URL. It is empty if the
	// heartbeat is disabled.
	HeartbeatURLFile string

	// SSH, SecUpdate and UnitFail are nil if the feature is disabled.
	SSH       *sshlogin.Config
	SecUpdate *secupdate.Config
	UnitFail  *unitfail.Config
}

// Enabled returns the kinds of the optional features that are enabled.
func (c Config) Enabled() []string {
	var kinds []string
	if c.SSH != nil {
		kinds = append(kinds, kindSSHLoginAlert)
	}
	if c.SecUpdate != nil {
		kinds = append(kinds, kindSecurityUpdateAlert)
	}
	if c.UnitFail != nil {
		kinds = append(kinds, kindUnitFailureAlert)
	}
	if c.HeartbeatURLFile != "" {
		kinds = append(kinds, kindHeartbeat)
	}
	return kinds
}

type agentSpec struct {
	LogLevel   string `yaml:"logLevel"`
	JournalDir string `yaml:"journalDir"`
	StateDir   string `yaml:"stateDir"`
}

type discordNotifierSpec struct {
	WebhookURLSecret string `yaml:"webhookURLSecret"`
}

type heartbeatSpec struct {
	PingURLSecret string `yaml:"pingURLSecret"`
}

type sshLoginAlertSpec struct {
	Units []string `yaml:"units"`
	Comms []string `yaml:"comms"`
	Exes  []string `yaml:"exes"`
}

type securityUpdateAlertSpec struct {
	Units []string `yaml:"units"`
	Comms []string `yaml:"comms"`
}

type unitFailureAlertSpec struct {
	Ignore []string `yaml:"ignore"`
}

func defaultAgentSpec() agentSpec {
	return agentSpec{LogLevel: defaultLogLevel, JournalDir: defaultJournalDir, StateDir: defaultStateDir}
}

func defaultSSHLoginAlertSpec() sshLoginAlertSpec {
	c := sshlogin.DefaultConfig()
	return sshLoginAlertSpec{Units: c.Units, Comms: c.Comms, Exes: c.Exes}
}

func defaultSecurityUpdateAlertSpec() securityUpdateAlertSpec {
	c := secupdate.DefaultConfig()
	return securityUpdateAlertSpec{Units: c.Units, Comms: c.Comms}
}

func defaultUnitFailureAlertSpec() unitFailureAlertSpec {
	return unitFailureAlertSpec{Ignore: unitfail.DefaultConfig().Ignore}
}

// document is the common shape of every resource.
type document[S any] struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Spec       S      `yaml:"spec"`
}

// header is a document whose spec is decoded once its kind is known.
type header = document[yaml.Node]

// WriteDefault writes a configuration that enables every feature with its
// default settings.
func WriteDefault(w io.Writer) error {
	docs := []any{
		document[agentSpec]{APIVersion, kindAgent, defaultAgentSpec()},
		document[discordNotifierSpec]{APIVersion, kindDiscordNotifier, discordNotifierSpec{defaultWebhookSecret}},
		document[heartbeatSpec]{APIVersion, kindHeartbeat, heartbeatSpec{defaultHeartbeatSecret}},
		document[sshLoginAlertSpec]{APIVersion, kindSSHLoginAlert, defaultSSHLoginAlertSpec()},
		document[securityUpdateAlertSpec]{APIVersion, kindSecurityUpdateAlert, defaultSecurityUpdateAlertSpec()},
		document[unitFailureAlertSpec]{APIVersion, kindUnitFailureAlert, defaultUnitFailureAlertSpec()},
	}
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	for _, d := range docs {
		if err := enc.Encode(d); err != nil {
			return fmt.Errorf("config: write default: %w", err)
		}
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("config: write default: %w", err)
	}
	return nil
}

// Load builds a Config from the YAML file at path, or from the *.yaml and
// *.yml files directly inside it if path is a directory. It does not read the
// secret files that the configuration names.
func Load(path string) (Config, error) {
	files, err := configFiles(path)
	if err != nil {
		return Config{}, err
	}
	l := &loader{
		cfg: Config{
			JournalDir: defaultJournalDir,
			StateDir:   defaultStateDir,
			LogLevel:   slog.LevelInfo,
		},
		seen: make(map[string]string),
	}
	for _, f := range files {
		if err := l.loadFile(f); err != nil {
			return Config{}, err
		}
	}
	if _, ok := l.seen[kindDiscordNotifier]; !ok {
		return Config{}, fmt.Errorf("config: %s: no %s document", path, kindDiscordNotifier)
	}
	if l.cfg.SSH == nil && l.cfg.SecUpdate == nil && l.cfg.UnitFail == nil {
		return Config{}, fmt.Errorf("config: %s: no %s, %s or %s document", path, kindSSHLoginAlert, kindSecurityUpdateAlert, kindUnitFailureAlert)
	}
	return l.cfg, nil
}

func configFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	var files []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !e.Type().IsRegular() {
			continue
		}
		if ext := filepath.Ext(name); ext == ".yaml" || ext == ".yml" {
			files = append(files, filepath.Join(path, name))
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("config: %s: no *.yaml or *.yml files", path)
	}
	return files, nil
}

// appliers maps each kind to the function that validates its spec and
// stores the result in a Config.
var appliers = map[string]func(*Config, *yaml.Node) error{
	kindAgent:               applyAgent,
	kindDiscordNotifier:     applyDiscordNotifier,
	kindHeartbeat:           applyHeartbeat,
	kindSSHLoginAlert:       applySSHLoginAlert,
	kindSecurityUpdateAlert: applySecurityUpdateAlert,
	kindUnitFailureAlert:    applyUnitFailureAlert,
}

// loader accumulates the documents of all files into a Config.
type loader struct {
	cfg Config
	// seen maps each kind to the file that defined it.
	seen map[string]string
}

func (l *loader) loadFile(name string) error {
	data, err := readConfigFile(name)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var node yaml.Node
		if err := dec.Decode(&node); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("config: %s: %w", name, err)
		}
		if err := l.apply(name, &node); err != nil {
			return fmt.Errorf("config: %s: %w", name, err)
		}
	}
}

func readConfigFile(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if len(data) > maxConfigFileSize {
		return nil, fmt.Errorf("%s exceeds %d bytes", name, maxConfigFileSize)
	}
	return data, nil
}

// isEmptyDocument reports whether n is a document without content, such as
// the one between two consecutive separators.
func isEmptyDocument(n *yaml.Node) bool {
	if len(n.Content) == 0 {
		return true
	}
	c := n.Content[0]
	return c.Kind == yaml.ScalarNode && c.Tag == "!!null" && c.Value == ""
}

func (l *loader) apply(file string, doc *yaml.Node) error {
	if isEmptyDocument(doc) {
		return nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: document is not a mapping", root.Line)
	}
	var h header
	if err := checkKeys[header](root); err != nil {
		return err
	}
	if err := root.Decode(&h); err != nil {
		return err
	}
	if h.APIVersion != APIVersion {
		return fmt.Errorf("line %d: unsupported apiVersion %q (want %s)", root.Line, h.APIVersion, APIVersion)
	}
	applyKind, ok := appliers[h.Kind]
	if !ok {
		return fmt.Errorf("line %d: unknown kind %q", root.Line, h.Kind)
	}
	if first, dup := l.seen[h.Kind]; dup {
		return fmt.Errorf("%s: defined more than once (first in %s)", h.Kind, first)
	}
	l.seen[h.Kind] = file
	if err := applyKind(&l.cfg, &h.Spec); err != nil {
		return fmt.Errorf("%s: %w", h.Kind, err)
	}
	return nil
}

// checkKeys rejects mapping keys of n that T has no field for. yaml.Node.Decode
// ignores unknown keys, unlike a yaml.Decoder with KnownFields set.
func checkKeys[T any](n *yaml.Node) error {
	t := reflect.TypeFor[T]()
	known := make(map[string]bool, t.NumField())
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ",")
		known[name] = true
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i]; !known[k.Value] {
			return fmt.Errorf("line %d: unknown field %q", k.Line, k.Value)
		}
	}
	return nil
}

// decodeSpec decodes n into dst, which holds the defaults. An absent or empty
// spec leaves the defaults in place.
func decodeSpec[T any](n *yaml.Node, dst *T) error {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n.Kind == 0 || n.Tag == "!!null" {
		return nil
	}
	if n.Kind == yaml.MappingNode {
		if err := checkKeys[T](n); err != nil {
			return err
		}
	}
	return n.Decode(dst)
}

func applyAgent(c *Config, n *yaml.Node) error {
	spec := defaultAgentSpec()
	if err := decodeSpec(n, &spec); err != nil {
		return err
	}
	level, err := parseLevel(spec.LogLevel)
	if err != nil {
		return fmt.Errorf("spec.logLevel: %w", err)
	}
	if err := checkPath(spec.JournalDir); err != nil {
		return fmt.Errorf("spec.journalDir: %w", err)
	}
	if err := checkPath(spec.StateDir); err != nil {
		return fmt.Errorf("spec.stateDir: %w", err)
	}
	c.LogLevel, c.JournalDir, c.StateDir = level, spec.JournalDir, spec.StateDir
	return nil
}

func applyDiscordNotifier(c *Config, n *yaml.Node) error {
	spec := discordNotifierSpec{WebhookURLSecret: defaultWebhookSecret}
	if err := decodeSpec(n, &spec); err != nil {
		return err
	}
	if err := checkSecretName(spec.WebhookURLSecret); err != nil {
		return fmt.Errorf("spec.webhookURLSecret: %w", err)
	}
	c.DiscordWebhookFile = SecretDir + "/" + spec.WebhookURLSecret
	return nil
}

func applyHeartbeat(c *Config, n *yaml.Node) error {
	spec := heartbeatSpec{PingURLSecret: defaultHeartbeatSecret}
	if err := decodeSpec(n, &spec); err != nil {
		return err
	}
	if err := checkSecretName(spec.PingURLSecret); err != nil {
		return fmt.Errorf("spec.pingURLSecret: %w", err)
	}
	c.HeartbeatURLFile = SecretDir + "/" + spec.PingURLSecret
	return nil
}

func applySSHLoginAlert(c *Config, n *yaml.Node) error {
	spec := defaultSSHLoginAlertSpec()
	if err := decodeSpec(n, &spec); err != nil {
		return err
	}
	if err := checkList("units", spec.Units, nil); err != nil {
		return err
	}
	if err := checkList("comms", spec.Comms, nil); err != nil {
		return err
	}
	if err := checkList("exes", spec.Exes, checkPath); err != nil {
		return err
	}
	c.SSH = &sshlogin.Config{Units: spec.Units, Comms: spec.Comms, Exes: spec.Exes}
	return nil
}

func applySecurityUpdateAlert(c *Config, n *yaml.Node) error {
	spec := defaultSecurityUpdateAlertSpec()
	if err := decodeSpec(n, &spec); err != nil {
		return err
	}
	if err := checkList("units", spec.Units, nil); err != nil {
		return err
	}
	if err := checkList("comms", spec.Comms, nil); err != nil {
		return err
	}
	cfg := secupdate.DefaultConfig()
	cfg.Units, cfg.Comms = spec.Units, spec.Comms
	c.SecUpdate = &cfg
	return nil
}

func applyUnitFailureAlert(c *Config, n *yaml.Node) error {
	spec := defaultUnitFailureAlertSpec()
	if err := decodeSpec(n, &spec); err != nil {
		return err
	}
	for i, name := range spec.Ignore {
		if err := unitfail.CheckUnitName(name); err != nil {
			return fmt.Errorf("spec.ignore[%d]: %w", i, err)
		}
	}
	c.UnitFail = &unitfail.Config{Ignore: spec.Ignore}
	return nil
}

// checkList validates the list field. An empty list is an error because the
// way to disable a feature is to remove its document. check, if not nil, is
// applied to every item. Errors omit the items, which are external input.
func checkList(field string, items []string, check func(string) error) error {
	if len(items) == 0 {
		return fmt.Errorf("spec.%s: must not be empty", field)
	}
	for i, item := range items {
		switch {
		case item == "":
			return fmt.Errorf("spec.%s[%d]: empty item", field, i)
		case hasControl(item):
			return fmt.Errorf("spec.%s[%d]: item contains control characters", field, i)
		}
		if check == nil {
			continue
		}
		if err := check(item); err != nil {
			return fmt.Errorf("spec.%s[%d]: %w", field, i, err)
		}
	}
	return nil
}

// checkSecretName reports why name is not usable as a file name under
// SecretDir. The error omits name because a secret value pasted in place of
// the name would otherwise end up in the logs.
func checkSecretName(name string) error {
	if name == "" || len(name) > maxSecretNameLen {
		return fmt.Errorf("secret name length %d is out of range", len(name))
	}
	for i := range len(name) {
		c := name[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || !strings.ContainsRune("._-", rune(c))) {
			return fmt.Errorf("invalid secret name: character %d is not allowed (want letters, digits, '.', '_' or '-', starting with a letter or digit)", i+1)
		}
	}
	return nil
}

// ReadWebhookURL reads the webhook URL from the file at path. At most 4 KiB
// are read and surrounding whitespace is removed. Errors never include the
// file contents.
func ReadWebhookURL(path string) (string, error) {
	return readSecretFile(path, "webhook")
}

// ReadHeartbeatURL reads the heartbeat ping URL from the file at path. At most
// 4 KiB are read and surrounding whitespace is removed. Errors never include
// the file contents.
func ReadHeartbeatURL(path string) (string, error) {
	return readSecretFile(path, "heartbeat")
}

// readSecretFile reads a single-value secret file. what names the secret in
// error messages.
func readSecretFile(path, what string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("config: open %s file: %w", what, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxSecretFileSize+1))
	if err != nil {
		return "", fmt.Errorf("config: read %s file %q: %w", what, path, err)
	}
	if len(data) > maxSecretFileSize {
		return "", fmt.Errorf("config: %s file %q exceeds %d bytes", what, path, maxSecretFileSize)
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", fmt.Errorf("config: %s file %q is empty", what, path)
	}
	return value, nil
}

func parseLevel(v string) (slog.Level, error) {
	switch v {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown level %q (want debug, info, warn or error)", v)
	}
}

// checkPath reports why p is not a usable path. The error omits p because a
// secret may have been set in place of a path.
func checkPath(p string) error {
	if hasControl(p) {
		return errors.New("path contains control characters")
	}
	if !filepath.IsAbs(p) {
		return errors.New("path is not absolute")
	}
	return nil
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

// Package config loads the agent configuration from a YAML file.
//
// The file holds documents, each with an apiVersion, a kind and a spec. Every
// feature has its own kind and a feature whose kind is absent is disabled.
// Secret values are never part of the configuration: the container runtime
// mounts them as files at fixed paths.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/jhyeok1023/elwatch/internal/restic"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

const (
	// APIVersion is the only apiVersion that documents may use.
	APIVersion = "elwatch/v1alpha1"

	// DefaultPath is the configuration file used when none is given.
	DefaultPath = "/etc/elwatch/elwatch.yaml"

	// DiscordWebhookFile is the file holding the Discord webhook URL.
	DiscordWebhookFile = "/run/elwatch/secrets/discord-webhook"

	// HeartbeatURLFile is the file holding the Healthchecks.io ping URL.
	HeartbeatURLFile = "/run/elwatch/secrets/heartbeat-url"
)

const (
	kindAgent               = "Agent"
	kindDiscordNotifier     = "DiscordNotifier"
	kindHeartbeat           = "Heartbeat"
	kindSSHLoginAlert       = "SSHLoginAlert"
	kindSecurityUpdateAlert = "SecurityUpdateAlert"
	kindUnitFailureAlert    = "UnitFailureAlert"
	kindResticBackupAlert   = "ResticBackupAlert"
	kindResticCheckAlert    = "ResticCheckAlert"
)

const (
	defaultLogLevel   = "info"
	defaultJournalDir = "/var/log/journal"
	defaultStateDir   = "/var/lib/elwatch"
	maxSecretFileSize = 4 << 10
	maxConfigFileSize = 64 << 10

	// defaultStaleAfter allows a daily backup timer two hours of delay.
	defaultStaleAfter = "26h"
	defaultMaxRunTime = "48h"
	minResticDuration = time.Hour
)

// Config is the agent configuration.
type Config struct {
	JournalDir string
	StateDir   string
	LogLevel   slog.Level

	// Heartbeat reports whether a heartbeat is sent to Healthchecks.io.
	Heartbeat bool

	// SSH, SecUpdate, UnitFail, ResticBackup and ResticCheck are nil if the
	// feature is disabled.
	SSH          *sshlogin.Config
	SecUpdate    *secupdate.Config
	UnitFail     *unitfail.Config
	ResticBackup *ResticBackup
	ResticCheck  *restic.Config
}

// ResticBackup configures restic backup alerts.
type ResticBackup struct {
	Collector restic.Config
	// StaleAfter is how long without a new snapshot is notified as a missing
	// backup.
	StaleAfter time.Duration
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
	if c.ResticBackup != nil {
		kinds = append(kinds, kindResticBackupAlert)
	}
	if c.ResticCheck != nil {
		kinds = append(kinds, kindResticCheckAlert)
	}
	if c.Heartbeat {
		kinds = append(kinds, kindHeartbeat)
	}
	return kinds
}

type agentSpec struct {
	LogLevel   string `yaml:"logLevel"`
	JournalDir string `yaml:"journalDir"`
	StateDir   string `yaml:"stateDir"`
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

type resticBackupAlertSpec struct {
	Units      []string `yaml:"units"`
	Comms      []string `yaml:"comms"`
	StaleAfter string   `yaml:"staleAfter"`
	MaxRunTime string   `yaml:"maxRunTime"`
}

type resticCheckAlertSpec struct {
	Units []string `yaml:"units"`
	Comms []string `yaml:"comms"`
}

// header holds the fields that select how a document is decoded.
type header struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
}

// document is the complete shape of a resource whose spec has type S.
type document[S any] struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Spec       S      `yaml:"spec"`
}

// appliers maps each kind to the function that decodes the next document of
// a decoder as that kind, validates its spec and stores the result in a
// Config.
var appliers = map[string]func(*Config, *yaml.Decoder) error{
	kindAgent:               applyAgent,
	kindDiscordNotifier:     applyDiscordNotifier,
	kindHeartbeat:           applyHeartbeat,
	kindSSHLoginAlert:       applySSHLoginAlert,
	kindSecurityUpdateAlert: applySecurityUpdateAlert,
	kindUnitFailureAlert:    applyUnitFailureAlert,
	kindResticBackupAlert:   applyResticBackupAlert,
	kindResticCheckAlert:    applyResticCheckAlert,
}

var kindList = strings.Join(slices.Sorted(maps.Keys(appliers)), ", ")

// Load builds a Config from the YAML file at path. It does not read the
// secret files.
func Load(path string) (Config, error) {
	data, err := readConfigFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	cfg, err := parse(data)
	if err != nil {
		return Config{}, fmt.Errorf("config: %s: %w", path, err)
	}
	return cfg, nil
}

func readConfigFile(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory, want a file", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if len(data) > maxConfigFileSize {
		return nil, fmt.Errorf("%s exceeds %d bytes", name, maxConfigFileSize)
	}
	return data, nil
}

// parse decodes every document of data twice in lockstep: headers reads the
// apiVersion and kind, which select the type that docs then decodes the same
// document into. Only docs rejects unknown keys, because a yaml.Node cannot be
// decoded with KnownFields.
func parse(data []byte) (Config, error) {
	cfg := Config{
		JournalDir: defaultJournalDir,
		StateDir:   defaultStateDir,
		LogLevel:   slog.LevelInfo,
	}
	headers := yaml.NewDecoder(bytes.NewReader(data))
	docs := yaml.NewDecoder(bytes.NewReader(data))
	docs.KnownFields(true)
	seen := make(map[string]bool)
	for {
		var node yaml.Node
		if err := headers.Decode(&node); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return Config{}, yamlError(err)
		}
		root := documentRoot(&node)
		if root == nil {
			if err := docs.Decode(&yaml.Node{}); err != nil {
				return Config{}, yamlError(err)
			}
			continue
		}
		if root.Kind != yaml.MappingNode {
			return Config{}, fmt.Errorf("line %d: document is not a mapping", root.Line)
		}
		var h header
		if err := root.Decode(&h); err != nil {
			return Config{}, yamlError(err)
		}
		if h.APIVersion != APIVersion {
			return Config{}, fmt.Errorf("line %d: unsupported apiVersion (want %s)", root.Line, APIVersion)
		}
		apply, ok := appliers[h.Kind]
		if !ok {
			return Config{}, fmt.Errorf("line %d: unknown kind (want one of %s)", root.Line, kindList)
		}
		if seen[h.Kind] {
			return Config{}, fmt.Errorf("line %d: %s defined more than once", root.Line, h.Kind)
		}
		seen[h.Kind] = true
		if err := apply(&cfg, docs); err != nil {
			return Config{}, fmt.Errorf("%s document at line %d: %w", h.Kind, root.Line, err)
		}
	}
	if !seen[kindDiscordNotifier] {
		return Config{}, fmt.Errorf("no %s document", kindDiscordNotifier)
	}
	if cfg.SSH == nil && cfg.SecUpdate == nil && cfg.UnitFail == nil && cfg.ResticBackup == nil && cfg.ResticCheck == nil {
		return Config{}, fmt.Errorf("no %s, %s, %s, %s or %s document",
			kindSSHLoginAlert, kindSecurityUpdateAlert, kindUnitFailureAlert, kindResticBackupAlert, kindResticCheckAlert)
	}
	if cfg.ResticBackup != nil && cfg.ResticCheck != nil {
		for _, u := range cfg.ResticCheck.Units {
			if slices.Contains(cfg.ResticBackup.Collector.Units, u) {
				return Config{}, fmt.Errorf("%s and %s list the same unit", kindResticBackupAlert, kindResticCheckAlert)
			}
		}
	}
	return cfg, nil
}

// documentRoot returns the content of the document node n, or nil if the
// document is empty or null.
func documentRoot(n *yaml.Node) *yaml.Node {
	if len(n.Content) == 0 {
		return nil
	}
	root := n.Content[0]
	if root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null" {
		return nil
	}
	return root
}

// yamlError replaces each message of a *yaml.TypeError with its line and a
// fixed reason. The messages quote keys and values from the file, and a
// misplaced secret must not reach the logs. Other YAML errors can quote the
// input as well, so only their line number is kept.
func yamlError(err error) error {
	var te *yaml.TypeError
	if !errors.As(err, &te) {
		if line, ok := errorLine(err.Error()); ok {
			return fmt.Errorf("line %d: invalid YAML", line)
		}
		return errors.New("invalid YAML")
	}
	msgs := make([]string, len(te.Errors))
	for i, m := range te.Errors {
		if line, ok := errorLine(m); ok {
			msgs[i] = fmt.Sprintf("line %d: %s", line, typeErrorReason(m))
			continue
		}
		msgs[i] = typeErrorReason(m)
	}
	return errors.New(strings.Join(msgs, "; "))
}

// errorLine returns the line number of a yaml.v3 message that starts with
// "line N:" or "yaml: line N:".
func errorLine(msg string) (int, bool) {
	var line int
	if _, err := fmt.Sscanf(strings.TrimPrefix(msg, "yaml: "), "line %d:", &line); err != nil {
		return 0, false
	}
	return line, true
}

func typeErrorReason(msg string) string {
	switch {
	case strings.Contains(msg, " not found in type "):
		return "unknown field"
	case strings.Contains(msg, " already defined at line "), strings.Contains(msg, " already set in type "):
		return "duplicate key"
	case strings.Contains(msg, "cannot unmarshal "):
		return "value has the wrong type"
	default:
		return "invalid value"
	}
}

// decodeSpec decodes the next document of dec as a document[S] whose spec
// starts from *spec, and stores the decoded spec in *spec. An absent or null
// spec leaves *spec unchanged.
func decodeSpec[S any](dec *yaml.Decoder, spec *S) error {
	doc := document[S]{Spec: *spec}
	if err := dec.Decode(&doc); err != nil {
		return yamlError(err)
	}
	*spec = doc.Spec
	return nil
}

func applyAgent(c *Config, dec *yaml.Decoder) error {
	spec := agentSpec{LogLevel: defaultLogLevel, JournalDir: defaultJournalDir, StateDir: defaultStateDir}
	if err := decodeSpec(dec, &spec); err != nil {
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

func applyDiscordNotifier(_ *Config, dec *yaml.Decoder) error {
	return decodeSpec(dec, &struct{}{})
}

func applyHeartbeat(c *Config, dec *yaml.Decoder) error {
	if err := decodeSpec(dec, &struct{}{}); err != nil {
		return err
	}
	c.Heartbeat = true
	return nil
}

func applySSHLoginAlert(c *Config, dec *yaml.Decoder) error {
	def := sshlogin.DefaultConfig()
	spec := sshLoginAlertSpec{Units: def.Units, Comms: def.Comms, Exes: def.Exes}
	if err := decodeSpec(dec, &spec); err != nil {
		return err
	}
	if err := checkList("units", spec.Units, unitfail.CheckUnitName); err != nil {
		return err
	}
	if err := checkList("comms", spec.Comms, checkComm); err != nil {
		return err
	}
	if err := checkList("exes", spec.Exes, checkPath); err != nil {
		return err
	}
	c.SSH = &sshlogin.Config{Units: spec.Units, Comms: spec.Comms, Exes: spec.Exes}
	return nil
}

func applySecurityUpdateAlert(c *Config, dec *yaml.Decoder) error {
	cfg := secupdate.DefaultConfig()
	spec := securityUpdateAlertSpec{Units: cfg.Units, Comms: cfg.Comms}
	if err := decodeSpec(dec, &spec); err != nil {
		return err
	}
	if err := checkList("units", spec.Units, unitfail.CheckUnitName); err != nil {
		return err
	}
	if err := checkList("comms", spec.Comms, checkComm); err != nil {
		return err
	}
	cfg.Units, cfg.Comms = spec.Units, spec.Comms
	c.SecUpdate = &cfg
	return nil
}

func applyUnitFailureAlert(c *Config, dec *yaml.Decoder) error {
	spec := unitFailureAlertSpec{Ignore: unitfail.DefaultConfig().Ignore}
	if err := decodeSpec(dec, &spec); err != nil {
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

func applyResticBackupAlert(c *Config, dec *yaml.Decoder) error {
	cfg := restic.DefaultBackupConfig()
	spec := resticBackupAlertSpec{Units: cfg.Units, Comms: cfg.Comms, StaleAfter: defaultStaleAfter, MaxRunTime: defaultMaxRunTime}
	if err := decodeSpec(dec, &spec); err != nil {
		return err
	}
	if err := checkList("units", spec.Units, unitfail.CheckUnitName); err != nil {
		return err
	}
	if err := checkList("comms", spec.Comms, checkComm); err != nil {
		return err
	}
	staleAfter, err := parseResticDuration("staleAfter", spec.StaleAfter, defaultStaleAfter)
	if err != nil {
		return err
	}
	if cfg.MaxRunTime, err = parseResticDuration("maxRunTime", spec.MaxRunTime, defaultMaxRunTime); err != nil {
		return err
	}
	cfg.Units, cfg.Comms = spec.Units, spec.Comms
	c.ResticBackup = &ResticBackup{Collector: cfg, StaleAfter: staleAfter}
	return nil
}

// parseResticDuration parses the duration field. The error omits the value,
// which is external input.
func parseResticDuration(field, value, example string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d < minResticDuration {
		return 0, fmt.Errorf("spec.%s: want a duration of at least %v, such as %s", field, minResticDuration, example)
	}
	return d, nil
}

// applyResticCheckAlert has no default units, because no check unit name is
// common enough to assume.
func applyResticCheckAlert(c *Config, dec *yaml.Decoder) error {
	cfg := restic.DefaultCheckConfig()
	spec := resticCheckAlertSpec{Units: cfg.Units, Comms: cfg.Comms}
	if err := decodeSpec(dec, &spec); err != nil {
		return err
	}
	if err := checkList("units", spec.Units, unitfail.CheckUnitName); err != nil {
		return err
	}
	if err := checkList("comms", spec.Comms, checkComm); err != nil {
		return err
	}
	cfg.Units, cfg.Comms = spec.Units, spec.Comms
	c.ResticCheck = &cfg
	return nil
}

// maxCommLen is the longest _COMM value: the kernel truncates a process name
// to TASK_COMM_LEN - 1 bytes, so a longer entry could never match.
const maxCommLen = 15

func checkComm(comm string) error {
	if len(comm) > maxCommLen {
		return fmt.Errorf("process name is longer than %d bytes", maxCommLen)
	}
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
		return 0, errors.New("unknown level (want debug, info, warn or error)")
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

// Package config loads the agent configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

const (
	defaultJournalDir       = "/var/log/journal"
	defaultStateDir         = "/var/lib/elwatch"
	defaultWebhookFile      = "/run/elwatch/discord-webhook"
	defaultHeartbeatURLFile = "/run/elwatch/heartbeat-url"

	maxSecretFileSize = 4 << 10
)

// Config is the agent configuration.
type Config struct {
	JournalDir string
	StateDir   string

	// DiscordWebhookFile is the path of the file holding the webhook URL. The
	// URL itself is never part of the configuration so that it cannot leak
	// through logging of the Config.
	DiscordWebhookFile string

	// HeartbeatURLFile is the path of the file holding the Healthchecks.io
	// ping URL, which is a secret like the webhook URL.
	HeartbeatURLFile string

	SSH       sshlogin.Config
	SecUpdate secupdate.Config
	UnitFail  unitfail.Config
	LogLevel  slog.Level
}

// Load builds a Config from environment variables read through getenv, using
// defaults for variables that are unset or empty.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		SSH:       sshlogin.DefaultConfig(),
		SecUpdate: secupdate.DefaultConfig(),
		UnitFail:  unitfail.DefaultConfig(),
	}

	var err error
	if cfg.JournalDir, err = pathVar(getenv, "ELWATCH_JOURNAL_DIR", defaultJournalDir); err != nil {
		return Config{}, err
	}
	if cfg.StateDir, err = pathVar(getenv, "ELWATCH_STATE_DIR", defaultStateDir); err != nil {
		return Config{}, err
	}
	if cfg.DiscordWebhookFile, err = pathVar(getenv, "ELWATCH_DISCORD_WEBHOOK_FILE", defaultWebhookFile); err != nil {
		return Config{}, err
	}
	if cfg.HeartbeatURLFile, err = pathVar(getenv, "ELWATCH_HEARTBEAT_URL_FILE", defaultHeartbeatURLFile); err != nil {
		return Config{}, err
	}

	if cfg.SSH.Units, err = listVar(getenv, "ELWATCH_SSH_UNITS", cfg.SSH.Units, false); err != nil {
		return Config{}, err
	}
	if cfg.SSH.Comms, err = listVar(getenv, "ELWATCH_SSH_COMMS", cfg.SSH.Comms, false); err != nil {
		return Config{}, err
	}
	if cfg.SSH.Exes, err = listVar(getenv, "ELWATCH_SSH_EXES", cfg.SSH.Exes, true); err != nil {
		return Config{}, err
	}
	if cfg.SecUpdate.Units, err = listVar(getenv, "ELWATCH_SECUPDATE_UNITS", cfg.SecUpdate.Units, false); err != nil {
		return Config{}, err
	}
	if cfg.SecUpdate.Comms, err = listVar(getenv, "ELWATCH_SECUPDATE_COMMS", cfg.SecUpdate.Comms, false); err != nil {
		return Config{}, err
	}
	if cfg.UnitFail.Ignore, err = listVar(getenv, "ELWATCH_UNITFAIL_IGNORE", cfg.UnitFail.Ignore, false); err != nil {
		return Config{}, err
	}
	for _, name := range cfg.UnitFail.Ignore {
		if err := unitfail.CheckUnitName(name); err != nil {
			return Config{}, fmt.Errorf("config: ELWATCH_UNITFAIL_IGNORE: %w", err)
		}
	}

	if cfg.LogLevel, err = levelVar(getenv, "ELWATCH_LOG_LEVEL"); err != nil {
		return Config{}, err
	}
	return cfg, nil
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

func pathVar(getenv func(string) string, name, def string) (string, error) {
	v := getenv(name)
	if v == "" {
		return def, nil
	}
	if err := checkPath(v); err != nil {
		return "", fmt.Errorf("config: %s: %w", name, err)
	}
	return v, nil
}

func listVar(getenv func(string) string, name string, def []string, paths bool) ([]string, error) {
	raw := getenv(name)
	if raw == "" {
		return def, nil
	}
	items := strings.Split(raw, ",")
	for i, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			return nil, fmt.Errorf("config: %s: empty list item", name)
		}
		if hasControl(item) {
			return nil, fmt.Errorf("config: %s: item contains control characters", name)
		}
		if paths {
			if err := checkPath(item); err != nil {
				return nil, fmt.Errorf("config: %s: %w", name, err)
			}
		}
		items[i] = item
	}
	return items, nil
}

func levelVar(getenv func(string) string, name string) (slog.Level, error) {
	switch v := getenv(name); v {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("config: %s: unknown level %q (want debug, info, warn or error)", name, v)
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

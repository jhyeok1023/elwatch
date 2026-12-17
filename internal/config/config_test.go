package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	got, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Config{
		JournalDir:         "/var/log/journal",
		StateDir:           "/var/lib/elwatch",
		DiscordWebhookFile: "/run/elwatch/discord-webhook",
		HeartbeatURLFile:   "/run/elwatch/heartbeat-url",
		SSH:                sshlogin.DefaultConfig(),
		SecUpdate:          secupdate.DefaultConfig(),
		UnitFail:           unitfail.DefaultConfig(),
		LogLevel:           slog.LevelInfo,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v, want %+v", got, want)
	}
}

func TestLoadOverrides(t *testing.T) {
	got, err := Load(env(map[string]string{
		"ELWATCH_JOURNAL_DIR":          "/j",
		"ELWATCH_STATE_DIR":            "/s",
		"ELWATCH_DISCORD_WEBHOOK_FILE": "/w",
		"ELWATCH_HEARTBEAT_URL_FILE":   "/h",
		"ELWATCH_SSH_UNITS":            "sshd.service, ssh.service",
		"ELWATCH_SSH_COMMS":            "sshd",
		"ELWATCH_SSH_EXES":             "/usr/sbin/sshd",
		"ELWATCH_SECUPDATE_UNITS":      "a.service",
		"ELWATCH_SECUPDATE_COMMS":      "x,y",
		"ELWATCH_UNITFAIL_IGNORE":      "a.service, getty@tty1.service",
		"ELWATCH_LOG_LEVEL":            "debug",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.JournalDir != "/j" || got.StateDir != "/s" || got.DiscordWebhookFile != "/w" || got.HeartbeatURLFile != "/h" {
		t.Errorf("paths = %q %q %q %q", got.JournalDir, got.StateDir, got.DiscordWebhookFile, got.HeartbeatURLFile)
	}
	if want := []string{"sshd.service", "ssh.service"}; !reflect.DeepEqual(got.SSH.Units, want) {
		t.Errorf("SSH.Units = %v, want %v", got.SSH.Units, want)
	}
	if want := []string{"x", "y"}; !reflect.DeepEqual(got.SecUpdate.Comms, want) {
		t.Errorf("SecUpdate.Comms = %v, want %v", got.SecUpdate.Comms, want)
	}
	if want := []string{"a.service", "getty@tty1.service"}; !reflect.DeepEqual(got.UnitFail.Ignore, want) {
		t.Errorf("UnitFail.Ignore = %v, want %v", got.UnitFail.Ignore, want)
	}
	if got.SecUpdate.IdleTimeout != secupdate.DefaultConfig().IdleTimeout {
		t.Errorf("SecUpdate defaults not kept")
	}
	if got.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v", got.LogLevel)
	}
}

func TestLoadInvalid(t *testing.T) {
	tests := map[string]map[string]string{
		"relative dir":      {"ELWATCH_STATE_DIR": "state"},
		"control in dir":    {"ELWATCH_JOURNAL_DIR": "/a\nb"},
		"empty item":        {"ELWATCH_SSH_UNITS": "a,,b"},
		"trailing comma":    {"ELWATCH_SSH_COMMS": "a,"},
		"control item":      {"ELWATCH_SECUPDATE_UNITS": "a\x00"},
		"relative exe":      {"ELWATCH_SSH_EXES": "sshd"},
		"unit without type": {"ELWATCH_UNITFAIL_IGNORE": "nginx"},
		"unit with space":   {"ELWATCH_UNITFAIL_IGNORE": "a b.service"},
		"empty unit item":   {"ELWATCH_UNITFAIL_IGNORE": "a.service,"},
		"bad level":         {"ELWATCH_LOG_LEVEL": "trace"},
	}
	for name, m := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(env(m)); err == nil {
				t.Error("Load succeeded, want error")
			}
		})
	}
}

func TestLoadPathErrorHidesValue(t *testing.T) {
	const url = "https://discord.com/api/webhooks/1/secret-token"
	for _, name := range []string{"ELWATCH_DISCORD_WEBHOOK_FILE", "ELWATCH_HEARTBEAT_URL_FILE", "ELWATCH_STATE_DIR", "ELWATCH_SSH_EXES", "ELWATCH_UNITFAIL_IGNORE"} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(env(map[string]string{name: url}))
			if err == nil {
				t.Fatal("Load succeeded, want error")
			}
			if strings.Contains(err.Error(), "secret-token") {
				t.Errorf("error leaks value: %v", err)
			}
			if !strings.Contains(err.Error(), name) {
				t.Errorf("error %q does not name %s", err, name)
			}
		})
	}
}

func TestReadWebhookURL(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	got, err := ReadWebhookURL(write("ok", "  https://example.com/hook\n"))
	if err != nil || got != "https://example.com/hook" {
		t.Errorf("ReadWebhookURL = %q, %v", got, err)
	}

	secret := "https://secret.example/" + strings.Repeat("x", 5000)
	if _, err := ReadWebhookURL(write("big", secret)); err == nil {
		t.Error("oversized file accepted")
	} else if strings.Contains(err.Error(), "secret.example") {
		t.Errorf("error leaks contents: %v", err)
	}

	if _, err := ReadWebhookURL(write("empty", " \n")); err == nil {
		t.Error("empty file accepted")
	}
	if _, err := ReadWebhookURL(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing file accepted")
	}
}

func TestReadHeartbeatURL(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	got, err := ReadHeartbeatURL(write("ok", "  https://hc-ping.com/uuid\n"))
	if err != nil || got != "https://hc-ping.com/uuid" {
		t.Errorf("ReadHeartbeatURL = %q, %v", got, err)
	}

	secret := "https://secret.example/" + strings.Repeat("x", 5000)
	if _, err := ReadHeartbeatURL(write("big", secret)); err == nil {
		t.Error("oversized file accepted")
	} else if strings.Contains(err.Error(), "secret.example") {
		t.Errorf("error leaks contents: %v", err)
	}

	_, err = ReadHeartbeatURL(write("empty", " \n"))
	if err == nil {
		t.Error("empty file accepted")
	} else if !strings.Contains(err.Error(), "heartbeat") {
		t.Errorf("error %q does not mention heartbeat", err)
	}
	if _, err := ReadHeartbeatURL(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing file accepted")
	}
}

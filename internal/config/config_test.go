package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/restic"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

const (
	hdr         = "apiVersion: elwatch/v1alpha1\n"
	discordDoc  = hdr + "kind: DiscordNotifier\n"
	sshDoc      = hdr + "kind: SSHLoginAlert\n"
	updateDoc   = hdr + "kind: SecurityUpdateAlert\n"
	unitFailDoc = hdr + "kind: UnitFailureAlert\n"
	backupDoc   = hdr + "kind: ResticBackupAlert\n"
	checkDoc    = hdr + "kind: ResticCheckAlert\n"
	sep         = "---\n"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func loadDoc(t *testing.T, content string) (Config, error) {
	t.Helper()
	return Load(writeFile(t, t.TempDir(), "c.yaml", content))
}

func TestLoadFeatures(t *testing.T) {
	base := Config{
		JournalDir: "/var/log/journal",
		StateDir:   "/var/lib/elwatch",
		LogLevel:   slog.LevelInfo,
	}
	ssh := sshlogin.DefaultConfig()
	upd := secupdate.DefaultConfig()
	uf := unitfail.DefaultConfig()
	backup := ResticBackup{Collector: restic.DefaultBackupConfig(), StaleAfter: 26 * time.Hour}
	check := restic.DefaultCheckConfig()
	check.Units = []string{"restic-check.service"}

	tests := []struct {
		name string
		doc  string
		want func(Config) Config
	}{
		{
			name: "ssh only, spec omitted",
			doc:  discordDoc + sep + sshDoc,
			want: func(c Config) Config { c.SSH = &ssh; return c },
		},
		{
			name: "ssh with empty spec",
			doc:  discordDoc + sep + sshDoc + "spec: {}\n",
			want: func(c Config) Config { c.SSH = &ssh; return c },
		},
		{
			name: "ssh with null spec",
			doc:  discordDoc + sep + sshDoc + "spec:\n",
			want: func(c Config) Config { c.SSH = &ssh; return c },
		},
		{
			name: "security update only",
			doc:  discordDoc + sep + updateDoc + "spec: {}\n",
			want: func(c Config) Config { c.SecUpdate = &upd; return c },
		},
		{
			name: "unit failure only",
			doc:  discordDoc + sep + unitFailDoc,
			want: func(c Config) Config { c.UnitFail = &uf; return c },
		},
		{
			name: "restic backup only, spec omitted",
			doc:  discordDoc + sep + backupDoc,
			want: func(c Config) Config { c.ResticBackup = &backup; return c },
		},
		{
			name: "restic backup and check",
			doc: discordDoc + sep + backupDoc + "spec:\n  units: [b.service]\n  comms: [r]\n  staleAfter: 50h30m\n  maxRunTime: 72h\n" +
				sep + checkDoc + "spec:\n  units: [restic-check.service]\n",
			want: func(c Config) Config {
				b := backup
				b.Collector.Units = []string{"b.service"}
				b.Collector.Comms = []string{"r"}
				b.StaleAfter = 50*time.Hour + 30*time.Minute
				b.Collector.MaxRunTime = 72 * time.Hour
				c.ResticBackup = &b
				c.ResticCheck = &check
				return c
			},
		},
		{
			name: "heartbeat",
			doc:  discordDoc + sep + unitFailDoc + sep + hdr + "kind: Heartbeat\n",
			want: func(c Config) Config {
				c.UnitFail = &uf
				c.Heartbeat = true
				return c
			},
		},
		{
			name: "heartbeat with empty spec",
			doc:  discordDoc + "spec: {}\n" + sep + unitFailDoc + sep + hdr + "kind: Heartbeat\nspec:\n",
			want: func(c Config) Config {
				c.UnitFail = &uf
				c.Heartbeat = true
				return c
			},
		},
		{
			name: "partial override keeps other defaults",
			doc:  discordDoc + sep + sshDoc + "spec:\n  units: [ssh.service]\n",
			want: func(c Config) Config {
				s := ssh
				s.Units = []string{"ssh.service"}
				c.SSH = &s
				return c
			},
		},
		{
			name: "leading and trailing separators",
			doc:  sep + discordDoc + sep + unitFailDoc + sep,
			want: func(c Config) Config { c.UnitFail = &uf; return c },
		},
		{
			name: "empty, comment-only and null documents",
			doc:  "# comment\n" + sep + sep + "# comment\n" + sep + discordDoc + "--- ~\n" + "--- null\n" + sep + "null\n" + sep + unitFailDoc + "...\n",
			want: func(c Config) Config { c.UnitFail = &uf; return c },
		},
		{
			name: "full override",
			doc: hdr + `kind: Agent
spec:
  logLevel: debug
  journalDir: /j
  stateDir: /s
---
` + hdr + `kind: DiscordNotifier
---
` + hdr + `kind: Heartbeat
---
` + hdr + `kind: SSHLoginAlert
spec:
  units: [sshd.service, ssh.service]
  comms: [sshd]
  exes: [/usr/sbin/sshd]
---
` + hdr + `kind: SecurityUpdateAlert
spec:
  units: [a.service]
  comms: [x, y]
---
` + hdr + `kind: UnitFailureAlert
spec:
  ignore: [a.service, getty@tty1.service]
`,
			want: func(Config) Config {
				u := upd
				u.Units = []string{"a.service"}
				u.Comms = []string{"x", "y"}
				return Config{
					JournalDir: "/j",
					StateDir:   "/s",
					LogLevel:   slog.LevelDebug,
					Heartbeat:  true,
					SSH:        &sshlogin.Config{Units: []string{"sshd.service", "ssh.service"}, Comms: []string{"sshd"}, Exes: []string{"/usr/sbin/sshd"}},
					SecUpdate:  &u,
					UnitFail:   &unitfail.Config{Ignore: []string{"a.service", "getty@tty1.service"}},
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadDoc(t, tt.doc)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if want := tt.want(base); !reflect.DeepEqual(got, want) {
				t.Errorf("Load = %+v, want %+v", got, want)
			}
		})
	}
}

func TestLoadErrors(t *testing.T) {
	valid := discordDoc + sep + unitFailDoc
	tests := []struct {
		name string
		doc  string
		want string
	}{
		{"no notifier", unitFailDoc, "no DiscordNotifier"},
		{"no alert kind", discordDoc, "no SSHLoginAlert"},
		{"only agent and heartbeat", discordDoc + sep + hdr + "kind: Heartbeat\n", "no SSHLoginAlert"},
		{"empty file", "", "no DiscordNotifier"},
		{"duplicate kind", valid + sep + unitFailDoc, "line 7: UnitFailureAlert defined more than once"},
		{"bad apiVersion", valid + sep + "apiVersion: v1\nkind: Agent\n", "line 7: unsupported apiVersion (want elwatch/v1alpha1)"},
		{"missing apiVersion", valid + sep + "kind: Agent\n", "unsupported apiVersion"},
		{"bad kind", valid + sep + hdr + "kind: Bogus\n", "line 7: unknown kind (want one of Agent, DiscordNotifier, Heartbeat, ResticBackupAlert, ResticCheckAlert, SSHLoginAlert, SecurityUpdateAlert, UnitFailureAlert)"},
		{"missing kind", valid + sep + hdr, "unknown kind"},
		{"apiVersion is a mapping", valid + sep + "apiVersion: {a: b}\nkind: Agent\n", "line 7: value has the wrong type"},
		{"unknown top-level key", valid + sep + hdr + "kind: Agent\nmetadata: {}\n", "Agent document at line 7: line 9: unknown field"},
		{"unknown spec key", discordDoc + sep + unitFailDoc + "spec:\n  ignor: [a.service]\n", "UnitFailureAlert document at line 4: line 7: unknown field"},
		{"unknown notifier spec key", discordDoc + "spec:\n  webhookURLSecret: x\n" + sep + unitFailDoc, "DiscordNotifier document at line 1: line 4: unknown field"},
		{"unknown heartbeat spec key", valid + sep + hdr + "kind: Heartbeat\nspec:\n  pingURLSecret: x\n", "Heartbeat document at line 7: line 10: unknown field"},
		{"unknown key behind alias", discordDoc + sep + sshDoc + "spec: &s {units: [a]}\nx: *s\n", "line 7: unknown field"},
		{"duplicate top-level key", valid + sep + hdr + "kind: Agent\nkind: Agent\n", "line 9: duplicate key"},
		{"duplicate spec key", discordDoc + sep + unitFailDoc + "spec:\n  ignore: []\n  ignore: []\n", "line 8: duplicate key"},
		{"duplicate unknown key", valid + sep + hdr + "kind: Agent\nx: 1\nx: 2\n", "line 10: duplicate key"},
		{"document is a list", valid + sep + "- a\n", "line 7: document is not a mapping"},
		{"document is a scalar", valid + sep + "text\n", "not a mapping"},
		{"spec is a list", discordDoc + sep + unitFailDoc + "spec: [a]\n", "UnitFailureAlert document at line 4: line 6: value has the wrong type"},
		{"wrong type", discordDoc + sep + sshDoc + "spec:\n  units: sshd.service\n", "line 7: value has the wrong type"},
		{"syntax error", valid + sep + "a: [\n", "yaml"},
		{"bad level", valid + sep + hdr + "kind: Agent\nspec:\n  logLevel: trace\n", "Agent document at line 7: spec.logLevel: unknown level (want debug, info, warn or error)"},
		{"relative state dir", valid + sep + hdr + "kind: Agent\nspec:\n  stateDir: state\n", "Agent document at line 7: spec.stateDir: path is not absolute"},
		{"control in journal dir", valid + sep + hdr + "kind: Agent\nspec:\n  journalDir: \"/a\\nb\"\n", "spec.journalDir: path contains control characters"},
		{"relative exe", discordDoc + sep + sshDoc + "spec:\n  exes: [/ok, sshd]\n", "SSHLoginAlert document at line 4: spec.exes[1]: path is not absolute"},
		{"control in unit", discordDoc + sep + sshDoc + "spec:\n  units: [\"a\\u0000\"]\n", "spec.units[0]: item contains control characters"},
		{"ssh unit without suffix", discordDoc + sep + sshDoc + "spec:\n  units: [sshd]\n", "SSHLoginAlert document at line 4: spec.units[0]: unit name has an unknown type suffix"},
		{"ssh unit with trailing space", discordDoc + sep + sshDoc + "spec:\n  units: [\"sshd.service \"]\n", "spec.units[0]: unit name contains an invalid character"},
		{"ssh template unit", discordDoc + sep + sshDoc + "spec:\n  units: [sshd@.service]\n", "spec.units[0]: unit name is a template without an instance"},
		{"ssh unit with equals", discordDoc + sep + sshDoc + "spec:\n  units: [a=b]\n", "spec.units[0]: unit name contains an invalid character"},
		{"update unit without suffix", discordDoc + sep + updateDoc + "spec:\n  units: [dnf-automatic]\n", "SecurityUpdateAlert document at line 4: spec.units[0]: unit name has an unknown type suffix"},
		{"update unit with trailing space", discordDoc + sep + updateDoc + "spec:\n  units: [\"a.service \"]\n", "spec.units[0]: unit name contains an invalid character"},
		{"update template unit", discordDoc + sep + updateDoc + "spec:\n  units: [dnf-automatic@.service]\n", "spec.units[0]: unit name is a template without an instance"},
		{"update unit with equals", discordDoc + sep + updateDoc + "spec:\n  units: [a=b]\n", "spec.units[0]: unit name contains an invalid character"},
		{"empty item", discordDoc + sep + updateDoc + "spec:\n  comms: [a, \"\"]\n", "spec.comms[1]: empty item"},
		{"empty units", discordDoc + sep + sshDoc + "spec:\n  units: []\n", "spec.units: must not be empty"},
		{"null units", discordDoc + sep + sshDoc + "spec:\n  units: ~\n", "spec.units: must not be empty"},
		{"long comm", discordDoc + sep + updateDoc + "spec:\n  comms: [abcdefghijklmnop]\n", "spec.comms[0]: process name is longer than 15 bytes"},
		{"long restic comm", discordDoc + sep + backupDoc + "spec:\n  comms: [abcdefghijklmnop]\n", "spec.comms[0]: process name is longer than 15 bytes"},
		{"empty comms", discordDoc + sep + updateDoc + "spec:\n  comms: []\n", "spec.comms: must not be empty"},
		{"empty exes", discordDoc + sep + sshDoc + "spec:\n  exes: []\n", "spec.exes: must not be empty"},
		{"unit without type", discordDoc + sep + unitFailDoc + "spec:\n  ignore: [nginx]\n", "spec.ignore[0]"},
		{"unit with space", discordDoc + sep + unitFailDoc + "spec:\n  ignore: [a.service, b c.service]\n", "spec.ignore[1]"},
		{"check without units", discordDoc + sep + checkDoc, "ResticCheckAlert document at line 4: spec.units: must not be empty"},
		{"bad staleAfter", discordDoc + sep + backupDoc + "spec:\n  staleAfter: daily\n", "spec.staleAfter: want a duration of at least 1h0m0s"},
		{"short staleAfter", discordDoc + sep + backupDoc + "spec:\n  staleAfter: 30m\n", "spec.staleAfter"},
		{"staleAfter number", discordDoc + sep + backupDoc + "spec:\n  staleAfter: 26\n", "spec.staleAfter"},
		{"short maxRunTime", discordDoc + sep + backupDoc + "spec:\n  maxRunTime: 10m\n", "spec.maxRunTime: want a duration of at least 1h0m0s, such as 48h"},
		{"empty restic comms", discordDoc + sep + backupDoc + "spec:\n  comms: []\n", "spec.comms: must not be empty"},
		{"template restic unit", discordDoc + sep + backupDoc + "spec:\n  units: [restic-backup@.service]\n", "spec.units[0]: unit name is a template without an instance"},
		{"restic check unit without suffix", discordDoc + sep + checkDoc + "spec:\n  units: [restic-check]\n", "spec.units[0]: unit name has an unknown type suffix"},
		{"shared restic unit", discordDoc + sep + backupDoc + sep + checkDoc + "spec:\n  units: [restic-backup.service]\n", "ResticBackupAlert and ResticCheckAlert list the same unit"},
		{"size cap", valid + "# " + strings.Repeat("x", maxConfigFileSize) + "\n", "exceeds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadDoc(t, tt.doc)
			if err == nil {
				t.Fatal("Load succeeded, want error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
			if !strings.HasPrefix(err.Error(), "config: ") {
				t.Errorf("error = %q, want prefix %q", err, "config: ")
			}
		})
	}
}

func TestLoadErrorNamesFile(t *testing.T) {
	p := writeFile(t, t.TempDir(), "a.yaml", discordDoc+sep+sshDoc+"spec:\n  exes: [/ok, sshd]\n")
	_, err := Load(p)
	want := "config: " + p + ": SSHLoginAlert document at line 4: spec.exes[1]: path is not absolute"
	if err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
}

func TestLoadErrorHidesValue(t *testing.T) {
	const url = "https://discord.com/api/webhooks/1/secret-token"
	tests := map[string]string{
		"journalDir":     hdr + "kind: Agent\nspec:\n  journalDir: " + url + "\n",
		"stateDir":       hdr + "kind: Agent\nspec:\n  stateDir: " + url + "\n",
		"logLevel":       hdr + "kind: Agent\nspec:\n  logLevel: " + url + "\n",
		"exes":           sshDoc + "spec:\n  exes: [" + url + "]\n",
		"ignore":         unitFailDoc + "spec:\n  ignore: [" + url + "]\n",
		"ssh units":      sshDoc + "spec:\n  units: [" + url + "]\n",
		"update units":   updateDoc + "spec:\n  units: [" + url + "]\n",
		"control":        updateDoc + "spec:\n  units: [\"" + url + "\\n\"]\n",
		"apiVersion":     "apiVersion: " + url + "\nkind: Agent\n",
		"kind":           hdr + "kind: " + url + "\n",
		"top key":        hdr + "kind: Agent\n" + url + ": x\n",
		"spec key":       hdr + "kind: DiscordNotifier\nspec:\n  " + url + ": x\n",
		"dup key":        hdr + "kind: Agent\nspec:\n  " + url + ": x\n  " + url + ": y\n",
		"wrong type":     sshDoc + "spec:\n  units: secret-token\n",
		"kind is map":    hdr + "kind: {secret-token: 1}\n",
		"bad int tag":    hdr + "kind: Agent\nspec:\n  logLevel: !!int secrettok\n",
		"unknown anchor": hdr + "kind: Agent\nspec:\n  logLevel: *secrettok\n",
	}
	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := loadDoc(t, discordDoc+sep+unitFailDoc+sep+doc)
			if err == nil {
				t.Fatal("Load succeeded, want error")
			}
			// yaml.v3 gives no line for an unknown anchor.
			if !strings.Contains(err.Error(), "line ") && name != "unknown anchor" {
				t.Errorf("error %q does not name the line", err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("error leaks value: %v", err)
			}
		})
	}
}

func TestLoadPathErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("Load(dir) error = %v, want a directory error", err)
	}
	if _, err := Load(filepath.Join(dir, "missing")); err == nil {
		t.Error("Load(missing) succeeded, want error")
	}
}

func TestLoadExample(t *testing.T) {
	got, err := Load("../../deploy/config/elwatch.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := []string{"SSHLoginAlert", "SecurityUpdateAlert", "UnitFailureAlert", "Heartbeat"}; !reflect.DeepEqual(got.Enabled(), want) {
		t.Errorf("Enabled = %v, want %v", got.Enabled(), want)
	}
}

func TestEnabled(t *testing.T) {
	got, err := loadDoc(t, discordDoc+sep+unitFailDoc)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"UnitFailureAlert"}; !reflect.DeepEqual(got.Enabled(), want) {
		t.Errorf("Enabled = %v, want %v", got.Enabled(), want)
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

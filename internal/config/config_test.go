package config

import (
	"bytes"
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

const (
	hdr         = "apiVersion: elwatch/v1alpha1\n"
	discordDoc  = hdr + "kind: DiscordNotifier\n"
	sshDoc      = hdr + "kind: SSHLoginAlert\n"
	updateDoc   = hdr + "kind: SecurityUpdateAlert\n"
	unitFailDoc = hdr + "kind: UnitFailureAlert\n"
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
		JournalDir:         "/var/log/journal",
		StateDir:           "/var/lib/elwatch",
		LogLevel:           slog.LevelInfo,
		DiscordWebhookFile: "/run/elwatch/secrets/elwatch-discord-webhook",
	}
	ssh := sshlogin.DefaultConfig()
	upd := secupdate.DefaultConfig()
	uf := unitfail.DefaultConfig()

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
			name: "heartbeat default secret",
			doc:  discordDoc + sep + unitFailDoc + sep + hdr + "kind: Heartbeat\n",
			want: func(c Config) Config {
				c.UnitFail = &uf
				c.HeartbeatURLFile = "/run/elwatch/secrets/elwatch-heartbeat-url"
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
			name: "full override",
			doc: hdr + `kind: Agent
spec:
  logLevel: debug
  journalDir: /j
  stateDir: /s
---
` + hdr + `kind: DiscordNotifier
spec:
  webhookURLSecret: my.hook_1
---
` + hdr + `kind: Heartbeat
spec:
  pingURLSecret: my-ping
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
					JournalDir:         "/j",
					StateDir:           "/s",
					LogLevel:           slog.LevelDebug,
					DiscordWebhookFile: "/run/elwatch/secrets/my.hook_1",
					HeartbeatURLFile:   "/run/elwatch/secrets/my-ping",
					SSH:                &sshlogin.Config{Units: []string{"sshd.service", "ssh.service"}, Comms: []string{"sshd"}, Exes: []string{"/usr/sbin/sshd"}},
					SecUpdate:          &u,
					UnitFail:           &unitfail.Config{Ignore: []string{"a.service", "getty@tty1.service"}},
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
		{"duplicate kind", valid + sep + unitFailDoc, "UnitFailureAlert: defined more than once"},
		{"bad apiVersion", valid + sep + "apiVersion: v1\nkind: Agent\n", `unsupported apiVersion "v1"`},
		{"missing apiVersion", valid + sep + "kind: Agent\n", "unsupported apiVersion"},
		{"bad kind", valid + sep + hdr + "kind: Bogus\n", `unknown kind "Bogus"`},
		{"missing kind", valid + sep + hdr, "unknown kind"},
		{"unknown top-level key", valid + sep + hdr + "kind: Agent\nmetadata: {}\n", `unknown field "metadata"`},
		{"unknown spec key", discordDoc + sep + unitFailDoc + "spec:\n  ignor: [a.service]\n", `unknown field "ignor"`},
		{"unknown key behind alias", discordDoc + sep + "&r\n" + sshDoc + "spec: *r\n", `unknown field "apiVersion"`},
		{"unknown spec key in agent", valid + sep + hdr + "kind: Agent\nspec:\n  level: info\n", `Agent: line 10: unknown field "level"`},
		{"duplicate top-level key", valid + sep + hdr + "kind: Agent\nkind: Agent\n", "already defined"},
		{"duplicate spec key", discordDoc + sep + unitFailDoc + "spec:\n  ignore: []\n  ignore: []\n", "already defined"},
		{"document is a list", valid + sep + "- a\n", "not a mapping"},
		{"document is a scalar", valid + sep + "text\n", "not a mapping"},
		{"spec is a list", discordDoc + sep + unitFailDoc + "spec: [a]\n", "UnitFailureAlert"},
		{"wrong type", discordDoc + sep + sshDoc + "spec:\n  units: sshd.service\n", "line 7"},
		{"syntax error", valid + sep + "a: [\n", "yaml"},
		{"bad level", valid + sep + hdr + "kind: Agent\nspec:\n  logLevel: trace\n", `spec.logLevel: unknown level "trace"`},
		{"relative state dir", valid + sep + hdr + "kind: Agent\nspec:\n  stateDir: state\n", "Agent: spec.stateDir: path is not absolute"},
		{"control in journal dir", valid + sep + hdr + "kind: Agent\nspec:\n  journalDir: \"/a\\nb\"\n", "spec.journalDir: path contains control characters"},
		{"relative exe", discordDoc + sep + sshDoc + "spec:\n  exes: [/ok, sshd]\n", "SSHLoginAlert: spec.exes[1]: path is not absolute"},
		{"control in unit", discordDoc + sep + sshDoc + "spec:\n  units: [\"a\\u0000\"]\n", "spec.units[0]: item contains control characters"},
		{"empty item", discordDoc + sep + updateDoc + "spec:\n  comms: [a, \"\"]\n", "spec.comms[1]: empty item"},
		{"empty units", discordDoc + sep + sshDoc + "spec:\n  units: []\n", "spec.units: must not be empty"},
		{"empty comms", discordDoc + sep + updateDoc + "spec:\n  comms: []\n", "spec.comms: must not be empty"},
		{"empty exes", discordDoc + sep + sshDoc + "spec:\n  exes: []\n", "spec.exes: must not be empty"},
		{"unit without type", discordDoc + sep + unitFailDoc + "spec:\n  ignore: [nginx]\n", "spec.ignore[0]"},
		{"unit with space", discordDoc + sep + unitFailDoc + "spec:\n  ignore: [a.service, b c.service]\n", "spec.ignore[1]"},
		{"secret path traversal", hdr + "kind: DiscordNotifier\nspec:\n  webhookURLSecret: ../x\n" + sep + unitFailDoc, `DiscordNotifier: spec.webhookURLSecret: invalid secret name: character 1 is not allowed`},
		{"secret with slash", hdr + "kind: DiscordNotifier\nspec:\n  webhookURLSecret: a/b\n" + sep + unitFailDoc, "invalid secret name"},
		{"secret starts with dot", hdr + "kind: DiscordNotifier\nspec:\n  webhookURLSecret: .x\n" + sep + unitFailDoc, "invalid secret name"},
		{"secret empty", hdr + "kind: DiscordNotifier\nspec:\n  webhookURLSecret: \"\"\n" + sep + unitFailDoc, "out of range"},
		{"secret too long", hdr + "kind: DiscordNotifier\nspec:\n  webhookURLSecret: " + strings.Repeat("a", 254) + "\n" + sep + unitFailDoc, "out of range"},
		{"bad heartbeat secret", valid + sep + hdr + "kind: Heartbeat\nspec:\n  pingURLSecret: ../x\n", "Heartbeat: spec.pingURLSecret"},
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
	want := "config: " + p + ": SSHLoginAlert: spec.exes[1]: path is not absolute"
	if err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
}

func TestLoadPathErrorHidesValue(t *testing.T) {
	const url = "https://discord.com/api/webhooks/1/secret-token"
	tests := map[string]string{
		"journalDir": hdr + "kind: Agent\nspec:\n  journalDir: " + url + "\n",
		"stateDir":   hdr + "kind: Agent\nspec:\n  stateDir: " + url + "\n",
		"exes":       sshDoc + "spec:\n  exes: [" + url + "]\n",
		"ignore":     unitFailDoc + "spec:\n  ignore: [" + url + "]\n",
		"control":    updateDoc + "spec:\n  units: [\"" + url + "\\n\"]\n",
		"webhook":    hdr + "kind: DiscordNotifier\nspec:\n  webhookURLSecret: " + url + "\n---\n" + sshDoc,
		"ping":       hdr + "kind: Heartbeat\nspec:\n  pingURLSecret: " + url + "\n---\n" + sshDoc,
	}
	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(doc, "DiscordNotifier") {
				doc = discordDoc + sep + doc
			}
			_, err := loadDoc(t, doc)
			if err == nil {
				t.Fatal("Load succeeded, want error")
			}
			if !strings.Contains(err.Error(), "spec.") {
				t.Errorf("error %q does not name the field", err)
			}
			if strings.Contains(err.Error(), "secret-token") {
				t.Errorf("error leaks value: %v", err)
			}
		})
	}
}

func TestLoadDirectory(t *testing.T) {
	t.Run("order and filter", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "20-ssh.yml", sshDoc)
		writeFile(t, dir, "10-base.yaml", discordDoc)
		writeFile(t, dir, "notes.txt", "not yaml: [")
		writeFile(t, dir, ".hidden.yaml", "not yaml: [")
		writeFile(t, dir, "UPPER.YAML", "not yaml: [")
		if err := os.Mkdir(filepath.Join(dir, "sub.yaml"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "sub.yaml"), "x.yaml", "not yaml: [")
		if err := os.Symlink(filepath.Join(dir, "10-base.yaml"), filepath.Join(dir, "link.yaml")); err != nil {
			t.Fatal(err)
		}

		got, err := Load(dir)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got.SSH == nil || got.DiscordWebhookFile == "" {
			t.Errorf("Load = %+v, want SSH and Discord set", got)
		}
	})

	t.Run("files are read by name", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "b.yaml", hdr+"kind: Agent\nspec:\n  stateDir: /b\n")
		writeFile(t, dir, "a.yaml", hdr+"kind: Agent\nspec:\n  stateDir: /a\n"+sep+discordDoc+sep+unitFailDoc)
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "b.yaml") || !strings.Contains(err.Error(), "first in "+filepath.Join(dir, "a.yaml")) {
			t.Errorf("error = %v, want duplicate Agent reported in b.yaml", err)
		}
	})

	t.Run("duplicate kind across files", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "a.yaml", discordDoc+sep+sshDoc)
		writeFile(t, dir, "b.yaml", sshDoc)
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "SSHLoginAlert: defined more than once") {
			t.Errorf("error = %v, want duplicate kind", err)
		}
	})

	t.Run("kinds split across files", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "a.yaml", discordDoc)
		writeFile(t, dir, "b.yaml", unitFailDoc)
		got, err := Load(dir)
		if err != nil || got.UnitFail == nil {
			t.Errorf("Load = %+v, %v, want UnitFail set", got, err)
		}
	})

	t.Run("no matching files", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "notes.txt", "x")
		if _, err := Load(dir); err == nil {
			t.Error("Load succeeded, want error")
		}
	})

	t.Run("missing path", func(t *testing.T) {
		if _, err := Load(filepath.Join(t.TempDir(), "missing")); err == nil {
			t.Error("Load succeeded, want error")
		}
	})
}

func TestWriteDefaultRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteDefault(&buf); err != nil {
		t.Fatalf("WriteDefault: %v", err)
	}
	got, err := loadDoc(t, buf.String())
	if err != nil {
		t.Fatalf("Load(default): %v\n%s", err, buf.String())
	}
	upd := secupdate.DefaultConfig()
	ssh := sshlogin.DefaultConfig()
	uf := unitfail.Config{Ignore: []string{}}
	want := Config{
		JournalDir:         "/var/log/journal",
		StateDir:           "/var/lib/elwatch",
		LogLevel:           slog.LevelInfo,
		DiscordWebhookFile: "/run/elwatch/secrets/elwatch-discord-webhook",
		HeartbeatURLFile:   "/run/elwatch/secrets/elwatch-heartbeat-url",
		SSH:                &ssh,
		SecUpdate:          &upd,
		UnitFail:           &uf,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load(default) = %+v, want %+v", got, want)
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

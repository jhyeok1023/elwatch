package main

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jhyeok1023/elwatch/internal/config"
	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/restic"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

type fakeSeeker struct {
	errs  map[string]error
	calls []string
}

func (f *fakeSeeker) Seek(cursor string) error {
	f.calls = append(f.calls, cursor)
	return f.errs[cursor]
}

func TestSeek(t *testing.T) {
	errIO := errors.New("io")
	invalid := fmt.Errorf("%w: test", journal.ErrInvalidCursor)
	tests := []struct {
		name        string
		cursor      string
		errs        map[string]error
		wantCalls   []string
		wantResumed bool
		wantErr     error
	}{
		{"first start", "", nil, []string{""}, false, nil},
		{"resume", "c", nil, []string{"c"}, true, nil},
		{"invalid cursor", "c", map[string]error{"c": invalid}, []string{"c", ""}, false, nil},
		{"other error", "c", map[string]error{"c": errIO}, []string{"c"}, false, errIO},
		{"fallback fails", "c", map[string]error{"c": invalid, "": errIO}, []string{"c", ""}, false, errIO},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &fakeSeeker{errs: tt.errs}
			resumed, err := seek(s, tt.cursor, slog.New(slog.DiscardHandler))
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("seek() error = %v, want %v", err, tt.wantErr)
			}
			if resumed != tt.wantResumed {
				t.Errorf("seek() resumed = %v, want %v", resumed, tt.wantResumed)
			}
			if !slices.Equal(s.calls, tt.wantCalls) {
				t.Errorf("Seek calls = %q, want %q", s.calls, tt.wantCalls)
			}
		})
	}
}

func TestJournalUnits(t *testing.T) {
	ssh := &sshlogin.Config{Units: []string{"sshd.service", "shared.service"}}
	upd := &secupdate.Config{Units: []string{"dnf.service", "shared.service"}}
	tests := []struct {
		name string
		cfg  config.Config
		want []string
	}{
		{"none", config.Config{}, nil},
		{"ssh only", config.Config{SSH: ssh}, []string{"shared.service", "sshd.service"}},
		{"secupdate only", config.Config{SecUpdate: upd}, []string{"dnf.service", "init.scope", "shared.service"}},
		{"unitfail only", config.Config{UnitFail: &unitfail.Config{}}, []string{"init.scope"}},
		{"ssh and unitfail", config.Config{SSH: ssh, UnitFail: &unitfail.Config{}}, []string{"init.scope", "shared.service", "sshd.service"}},
		{
			"restic",
			config.Config{
				ResticBackup: &config.ResticBackup{Collector: restic.Config{Units: []string{"restic-backup.service"}}},
				ResticCheck:  &restic.Config{Units: []string{"restic-check.service"}},
			},
			[]string{"init.scope", "restic-backup.service", "restic-check.service"},
		},
		{
			"all",
			config.Config{SSH: ssh, SecUpdate: upd, UnitFail: &unitfail.Config{}},
			[]string{"dnf.service", "init.scope", "shared.service", "sshd.service"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := journalUnits(tt.cfg); !slices.Equal(got, tt.want) {
				t.Errorf("journalUnits = %q, want %q", got, tt.want)
			}
		})
	}
}

func cli(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = runCLI(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestValidate(t *testing.T) {
	const header = "apiVersion: elwatch/v1alpha1\nkind: "
	good := header + "DiscordNotifier\n---\n" + header + "UnitFailureAlert\n"
	tests := []struct {
		name       string
		config     string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"valid", good, 0, "enabled features: UnitFailureAlert\nconfiguration is valid\n", ""},
		{"invalid", good + "---\n" + header + "SSHLoginAlert\nspec:\n  exes: [sshd]\n", 1, "", "SSHLoginAlert document at line 7: spec.exes[0]: path is not absolute"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := cli("validate", "-f", writeConfig(t, tt.config))
			if code != tt.wantCode || stdout != tt.wantStdout || !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("validate = %d, %q, %q; want %d, %q, stderr containing %q", code, stdout, stderr, tt.wantCode, tt.wantStdout, tt.wantStderr)
			}
		})
	}
}

func TestValidateMissingFile(t *testing.T) {
	code, stdout, stderr := cli("validate", "-f", filepath.Join(t.TempDir(), "missing.yaml"))
	if code != 1 || stdout != "" || stderr == "" {
		t.Errorf("validate = %d, %q, %q; want 1, empty stdout and an error", code, stdout, stderr)
	}
}

func TestValidateDirectory(t *testing.T) {
	code, stdout, stderr := cli("validate", "-f", t.TempDir())
	if code != 1 || stdout != "" || !strings.Contains(stderr, "is a directory") {
		t.Errorf("validate = %d, %q, %q; want 1, empty stdout and a directory error", code, stdout, stderr)
	}
}

func TestValidateExample(t *testing.T) {
	code, stdout, stderr := cli("validate", "-f", "../../deploy/config/elwatch.yaml")
	want := "enabled features: SSHLoginAlert, SecurityUpdateAlert, UnitFailureAlert, ResticBackupAlert, Heartbeat\nconfiguration is valid\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("validate = %d, %q, %q; want 0, %q", code, stdout, stderr, want)
	}
}

func TestUsageErrors(t *testing.T) {
	tests := map[string][]string{
		"unknown command":  {"frobnicate"},
		"unknown flag":     {"validate", "-x"},
		"unknown run flag": {"run", "-x"},
		"leading flag":     {"-x"},
		"extra argument":   {"validate", "a", "b"},
		"removed config":   {"config", "default"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := cli(args...)
			if code != 2 || stdout != "" || !strings.Contains(stderr, "usage:") {
				t.Errorf("runCLI(%q) = %d, %q, %q; want 2, empty stdout and usage", args, code, stdout, stderr)
			}
		})
	}
}

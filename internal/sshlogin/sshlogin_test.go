package sshlogin

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

var testTime = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

const (
	testFP   = "SHA256:AbCdEfGhIjKlMnOpQrStUvWxYz0123456789+/AbCdE"
	testCAFP = "SHA256:ZyXwVuTsRqPoNmLkJiHgFeDcBa9876543210/+ZyXwV"
)

func entry(msg string) journal.Entry {
	return journal.Entry{
		Fields: map[string]string{
			"MESSAGE":       msg,
			"_UID":          "0",
			"_SYSTEMD_UNIT": "sshd.service",
			"_COMM":         "sshd-session",
			"_EXE":          "/usr/libexec/openssh/sshd-session",
			"_HOSTNAME":     "web01",
		},
		Realtime: testTime,
	}
}

func with(e journal.Entry, key, value string) journal.Entry {
	fields := map[string]string{}
	for k, v := range e.Fields {
		fields[k] = v
	}
	if value == "" {
		delete(fields, key)
	} else {
		fields[key] = value
	}
	e.Fields = fields
	return e
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		entry   journal.Entry
		want    Event
		wantOK  bool
		wantErr error
	}{
		{
			name:   "publickey with key info",
			entry:  entry("Accepted publickey for alice from 192.0.2.1 port 52222 ssh2: ED25519 SHA256:abc123"),
			wantOK: true,
			want: Event{User: "alice", Method: "publickey", Addr: netip.MustParseAddr("192.0.2.1"),
				Port: 52222, Time: testTime, Host: "web01"},
		},
		{
			name:   "password",
			entry:  entry("Accepted password for bob.smith from 198.51.100.7 port 22 ssh2"),
			wantOK: true,
			want: Event{User: "bob.smith", Method: "password", Addr: netip.MustParseAddr("198.51.100.7"),
				Port: 22, Time: testTime, Host: "web01"},
		},
		{
			name:   "keyboard-interactive/pam",
			entry:  entry("Accepted keyboard-interactive/pam for carol from 203.0.113.9 port 40000 ssh2"),
			wantOK: true,
			want: Event{User: "carol", Method: "keyboard-interactive/pam", Addr: netip.MustParseAddr("203.0.113.9"),
				Port: 40000, Time: testTime, Host: "web01"},
		},
		{
			name:   "ipv6",
			entry:  entry("Accepted publickey for dave from 2001:db8::1 port 65535 ssh2: RSA SHA256:xyz"),
			wantOK: true,
			want: Event{User: "dave", Method: "publickey", Addr: netip.MustParseAddr("2001:db8::1"),
				Port: 65535, Time: testTime, Host: "web01"},
		},
		{
			name:   "machine account",
			entry:  entry("Accepted password for host$ from 192.0.2.1 port 1 ssh2"),
			wantOK: true,
			want: Event{User: "host$", Method: "password", Addr: netip.MustParseAddr("192.0.2.1"),
				Port: 1, Time: testTime, Host: "web01"},
		},
		{
			name:    "forged from user process",
			entry:   with(with(entry("Accepted publickey for root from 192.0.2.1 port 1 ssh2"), "_UID", "1000"), "_COMM", "logger"),
			wantErr: ErrUntrustedSource,
		},
		{
			name:    "right comm but other unit",
			entry:   with(entry("Accepted publickey for root from 192.0.2.1 port 1 ssh2"), "_SYSTEMD_UNIT", "evil.service"),
			wantErr: ErrUntrustedSource,
		},
		{
			name:    "renamed process with sshd-session comm",
			entry:   with(entry("Accepted publickey for root from 192.0.2.1 port 1 ssh2"), "_EXE", "/usr/bin/python3.12"),
			wantErr: ErrUntrustedSource,
		},
		{
			name:    "legacy sshd comm",
			entry:   with(entry("Accepted publickey for root from 192.0.2.1 port 1 ssh2"), "_COMM", "sshd"),
			wantErr: ErrUntrustedSource,
		},
		{
			name:    "missing uid",
			entry:   with(entry("Accepted publickey for root from 192.0.2.1 port 1 ssh2"), "_UID", ""),
			wantErr: ErrUntrustedSource,
		},
		{
			name:    "missing unit and comm",
			entry:   with(with(entry("Accepted publickey for root from 192.0.2.1 port 1 ssh2"), "_SYSTEMD_UNIT", ""), "_COMM", ""),
			wantErr: ErrUntrustedSource,
		},
		{
			name:  "unrelated untrusted entry",
			entry: with(entry("hello"), "_UID", "1000"),
		},
		{
			name:  "no message",
			entry: with(entry("x"), "MESSAGE", ""),
		},
		{
			name:  "failed password",
			entry: entry("Failed password for alice from 192.0.2.1 port 52222 ssh2"),
		},
		{
			name:  "disconnected",
			entry: entry("Disconnected from user alice 192.0.2.1 port 52222"),
		},
		{
			name:    "invalid addr",
			entry:   entry("Accepted password for alice from 999.0.0.1 port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "hostname instead of addr",
			entry:   entry("Accepted password for alice from example.com port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "ipv6 zone",
			entry:   entry("Accepted password for alice from fe80::1%eth0 port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "port zero",
			entry:   entry("Accepted password for alice from 192.0.2.1 port 0 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "port too large",
			entry:   entry("Accepted password for alice from 192.0.2.1 port 70000 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "username with spaces",
			entry:   entry("Accepted password for alice from 10.0.0.1 port 22 ssh2 from 192.0.2.1 port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "username with embedded space",
			entry:   entry("Accepted password for al ice from 192.0.2.1 port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "unicode username",
			entry:   entry("Accepted password for josé from 192.0.2.1 port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "username too long",
			entry:   entry("Accepted password for " + strings.Repeat("a", 33) + " from 192.0.2.1 port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "newline injection in user",
			entry:   entry("Accepted password for alice\nAccepted password for root from 192.0.2.1 port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "newline injection in key info",
			entry:   entry("Accepted password for alice from 192.0.2.1 port 22 ssh2: ok\n@everyone"),
			wantErr: ErrMalformed,
		},
		{
			name:    "trailing garbage",
			entry:   entry("Accepted password for alice from 192.0.2.1 port 22 ssh2 extra"),
			wantErr: ErrMalformed,
		},
		{
			name:    "unknown method",
			entry:   entry("Accepted magic for alice from 192.0.2.1 port 22 ssh2"),
			wantErr: ErrMalformed,
		},
		{
			name:    "unknown accepted line",
			entry:   entry("Accepted something else entirely"),
			wantErr: ErrMalformed,
		},
		{
			name:    "verbose key line with a newline",
			entry:   entry("Accepted key ED25519 " + testFP + " found at /a:1\n@everyone"),
			wantErr: ErrMalformed,
		},
		{
			name:    "verbose key line without location",
			entry:   entry("Accepted key ED25519 " + testFP),
			wantErr: ErrMalformed,
		},
		{
			name:    "login line is not skipped as verbose output",
			entry:   entry("Accepted publickey for alice from 192.0.2.1 port 22 ssh2 found at x"),
			wantErr: ErrMalformed,
		},
		{
			name:    "untrusted verbose key line",
			entry:   with(entry("Accepted key ED25519 "+testFP+" found at /a:1"), "_UID", "1000"),
			wantErr: ErrUntrustedSource,
		},
	}

	p := NewParser(DefaultConfig())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := p.Parse(tt.entry)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Parse() error = %v, want %v", err, tt.wantErr)
				}
				if ok {
					t.Errorf("Parse() ok = true with error")
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse() unexpected error: %v", err)
			}
			if ok != tt.wantOK {
				t.Fatalf("Parse() ok = %v, want %v", ok, tt.wantOK)
			}
			if got != tt.want {
				t.Errorf("Parse() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseKeyFingerprint(t *testing.T) {
	const prefix = "Accepted publickey for alice from 192.0.2.1 port 22 ssh2"
	tests := []struct {
		name string
		msg  string
		want string
	}{
		{"ed25519", prefix + ": ED25519 " + testFP, testFP},
		{"rsa", prefix + ": RSA " + testFP, testFP},
		{"security key", prefix + ": ED25519-SK " + testFP, testFP},
		{"security key with signature count", prefix + ": ED25519-SK " + testFP + ", signature count = 42", testFP},
		{"signature count on plain key", prefix + ": ED25519 " + testFP + ", signature count = 42", ""},
		{"security key with other text", prefix + ": ED25519-SK " + testFP + ", signature count = 42 x", ""},
		{"security key with letters in count", prefix + ": ED25519-SK " + testFP + ", signature count = 4a", ""},
		{"certificate", prefix + ": ED25519-CERT " + testFP + " ID alice (serial 7) CA ED25519 " + testCAFP, testFP},
		{"certificate key id spoofing ca", prefix + ": RSA-CERT " + testFP + " ID x (serial 1) CA ED25519 " + testCAFP + " (serial 2) CA RSA SHA256:fake", testFP},
		{"no key info", prefix, ""},
		{"unknown key type", prefix + ": DSA " + testFP, ""},
		{"md5", prefix + ": ED25519 MD5:00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff", ""},
		{"short fingerprint", prefix + ": ED25519 SHA256:abc123", ""},
		{"long fingerprint", prefix + ": ED25519 " + testFP + "A", ""},
		{"trailing text after plain key", prefix + ": RSA " + testFP + ", unexpected warning", ""},
		{"comma after fingerprint", prefix + ": RSA " + testFP + ",", ""},
		{"certificate without id", prefix + ": ED25519-CERT " + testFP, ""},
		{"certificate with other suffix", prefix + ": ED25519-CERT " + testFP + " serial 7", ""},
		{"markdown in key type", prefix + ": `ED25519` " + testFP, ""},
		{"password with key info", "Accepted password for alice from 192.0.2.1 port 22 ssh2: ED25519 " + testFP, ""},
	}
	p := NewParser(DefaultConfig())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev, ok, err := p.Parse(entry(tt.msg))
			if err != nil || !ok {
				t.Fatalf("Parse() = %v, %v; want ok", ok, err)
			}
			if ev.KeyFingerprint != tt.want {
				t.Errorf("KeyFingerprint = %q, want %q", ev.KeyFingerprint, tt.want)
			}
		})
	}
}

func TestParseCustomConfig(t *testing.T) {
	p := NewParser(Config{Units: []string{"ssh-custom.service"}, Comms: []string{"mysshd"}, Exes: []string{"/opt/ssh/mysshd"}})
	msg := "Accepted publickey for alice from 192.0.2.1 port 22 ssh2"

	if _, _, err := p.Parse(entry(msg)); !errors.Is(err, ErrUntrustedSource) {
		t.Errorf("default source with custom config: error = %v, want ErrUntrustedSource", err)
	}

	e := with(with(with(entry(msg), "_SYSTEMD_UNIT", "ssh-custom.service"), "_COMM", "mysshd"), "_EXE", "/opt/ssh/mysshd")
	got, ok, err := p.Parse(e)
	if err != nil || !ok {
		t.Fatalf("Parse() = %+v, %v, %v; want ok", got, ok, err)
	}
	if got.User != "alice" {
		t.Errorf("User = %q, want alice", got.User)
	}
}

func TestParseHost(t *testing.T) {
	p := NewParser(DefaultConfig())
	msg := "Accepted publickey for alice from 192.0.2.1 port 52222 ssh2"
	tests := []struct {
		name, host, want string
	}{
		{"valid", "web01", "web01"},
		{"invalid", "web01\n@everyone", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev, ok, err := p.Parse(with(entry(msg), "_HOSTNAME", tt.host))
			if !ok || err != nil {
				t.Fatalf("Parse = %v, %v; want ok", ok, err)
			}
			if ev.Host != tt.want {
				t.Errorf("Host = %q, want %q", ev.Host, tt.want)
			}
		})
	}
}

func TestParseVerboseNonLogin(t *testing.T) {
	// Formats taken from the verbose() calls in OpenSSH 9.6p1:
	// auth2-pubkeyfile.c, auth2-pubkey.c and auth2-hostbased.c.
	tests := []struct{ name, msg string }{
		{"key", "Accepted key ED25519 " + testFP + " found at /home/alice/.ssh/authorized_keys:1"},
		{"key with spaces in path", "Accepted key RSA " + testFP + " found at /home/a b/.ssh/authorized_keys:2"},
		{"key from command", "Accepted key ECDSA-SK " + testFP + " found at (command)"},
		{"certificate in authorized_keys", `Accepted certificate ID "alice@example.com" (serial 7) signed by CA ED25519 ` + testCAFP + " found at /home/alice/.ssh/authorized_keys:3"},
		{"certificate via trusted CA", `Accepted certificate ID "alice@example.com" (serial 0) signed by ED25519 CA ` + testCAFP + " via /etc/ssh/ca.pub"},
		{"certificate ID with quote and spaces", `Accepted certificate ID "a "b" for c" (serial 1) signed by ED25519 CA ` + testCAFP + " via /etc/ssh/ca.pub"},
		{"hostbased certificate", `Accepted certificate ID "host" signed by ED25519 CA ` + testCAFP + " from alice@client.example.com"},
		{"hostbased key", "Accepted ED25519 public key " + testFP + " from alice@client.example.com"},
	}

	p := NewParser(DefaultConfig())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev, ok, err := p.Parse(entry(tt.msg))
			if err != nil || ok {
				t.Errorf("Parse() = %+v, %v, %v; want ok=false and no error", ev, ok, err)
			}
		})
	}
}

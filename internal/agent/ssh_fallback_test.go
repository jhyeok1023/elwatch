package agent

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
)

func TestMalformedSSHSendsRawMessage(t *testing.T) {
	longUser := strings.Repeat("a", 64)
	oversized := "Accepted password for " + strings.Repeat("가", 5000) + " from 192.0.2.7 port 1 ssh2"
	tests := []struct {
		name string
		msg  string
		want string // defaults to msg
	}{
		{name: "domain user", msg: "Accepted password for alice@example.com from 192.0.2.7 port 1 ssh2"},
		{name: "ipv6 zone", msg: "Accepted publickey for alice from fe80::1%eth0 port 1 ssh2: ED25519 SHA256:abc"},
		{name: "method none", msg: "Accepted none for alice from 192.0.2.7 port 1 ssh2"},
		{name: "gssapi-keyex", msg: "Accepted gssapi-keyex for alice from 192.0.2.7 port 1 ssh2"},
		{name: "long username", msg: "Accepted password for " + longUser + " from 192.0.2.7 port 1 ssh2"},
		{
			name: "control and bidi characters",
			msg:  "Accepted password for a\x1b[31m‮b\xff\nc from 192.0.2.7 port 1 ssh2",
			want: "Accepted password for a�[31m�b��c from 192.0.2.7 port 1 ssh2",
		},
		{
			name: "oversized",
			msg:  oversized,
			want: string([]rune(oversized)[:maxRawSSHRunes-1]) + "…",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, []journal.Entry{sshEntry("c1", tt.msg)})
			h.run(t, func() bool { return len(h.store.Saved()) == 1 })

			msgs := h.notifier.Messages()
			if len(msgs) != 1 {
				t.Fatalf("got %d messages, want 1", len(msgs))
			}
			body := tt.want
			if body == "" {
				body = tt.msg
			}
			want := notify.Message{
				Title:        "SSH 로그인 알림: 형식 확인 필요",
				Severity:     notify.SeverityWarning,
				Fields:       []notify.Field{{Name: "호스트", Value: "odyssey", Short: true}},
				Body:         body,
				Preformatted: true,
				Time:         t0,
			}
			if !reflect.DeepEqual(msgs[0], want) {
				t.Errorf("message = %+v, want %+v", msgs[0], want)
			}
			if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1"}) {
				t.Errorf("saved = %v, want [c1]", got)
			}
			if logs := h.logs.String(); !strings.Contains(logs, "malformed sshd log") {
				t.Errorf("logs = %q, want a malformed sshd log warning", logs)
			}
		})
	}
}

func TestMalformedSSHInvalidHost(t *testing.T) {
	e := sshEntry("c1", "Accepted none for alice from 192.0.2.7 port 1 ssh2")
	e.Fields["_HOSTNAME"] = "web*01"
	h := newHarness(t, []journal.Entry{e})
	h.run(t, func() bool { return len(h.store.Saved()) == 1 })

	msgs := h.notifier.Messages()
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	if got := fieldMap(msgs[0])["호스트"]; got != unknownHost {
		t.Errorf("host = %q, want %q", got, unknownHost)
	}
}

func TestMalformedSSHFromUntrustedSourceNotNotified(t *testing.T) {
	e := sshEntry("c1", "Accepted none for alice@example.com from 192.0.2.7 port 1 ssh2")
	e.Fields["_UID"] = "1000"
	h := newHarness(t, []journal.Entry{e}, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return len(h.store.Saved()) == 1 })

	if n := len(h.notifier.Messages()); n != 0 {
		t.Errorf("got %d messages, want 0", n)
	}
	if logs := h.logs.String(); !strings.Contains(logs, "possible spoofed sshd log") {
		t.Errorf("logs = %q, want a spoofing warning", logs)
	}
}

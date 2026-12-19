package agent

import (
	"strings"
	"testing"

	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/state"
)

func TestUnrecognizedReportSendsOneRawAlert(t *testing.T) {
	tests := []struct {
		name  string
		lines []string
	}{
		{"korean updates", []string{
			"마지막 메타자료 만료확인(0:00:03 이전): 2026년 12월 15일 (화) 오전 07시 59분 09초.",
			"다음 최신화가 'odyssey'에서 사용 할 수 있습니다:",
			" 꾸러미                       구조     버전                   저장소       크기",
			" curl                         x86_64   8.12.1-9.el10_3        baseos      217 k",
		}},
		{"repo error", []string{
			"Errors during downloading metadata for repository 'baseos':",
			"Error: Failed to download metadata for repo 'baseos': Cannot download repomd.xml: Cannot download repodata/repomd.xml: All mirrors were tried",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			last := state.Notice{Fingerprint: secupdate.Fingerprint([]secupdate.Package{{Name: "kernel"}}), Time: t0.Add(-day)}
			h.notices.notice = last

			if got := h.runAll(t, []dailyRun{{0, tt.lines}}); got != 1 {
				t.Fatalf("got %d messages, want 1", got)
			}
			m := h.notifier.Messages()[0]
			if m.Title != "보안 업데이트 알림: 형식 확인 필요" || m.Body != strings.Join(tt.lines, "\n") || !m.Preformatted {
				t.Errorf("message = %+v", m)
			}
			if h.notices.notice != last {
				t.Errorf("last notice = %+v, want it kept as %+v", h.notices.notice, last)
			}
		})
	}
}

func TestHarmlessReportSendsNothing(t *testing.T) {
	h := newHarness(t, nil)
	lines := []string{
		"Last metadata expiration check: 0:00:18 ago on Tue Dec 15 07:59:09 2026.",
		"No security updates needed, but 2 updates available",
	}
	if got := h.runAll(t, []dailyRun{{0, lines}}); got != 0 {
		t.Errorf("got %d messages, want 0: %+v", got, h.notifier.Messages())
	}
}

func TestRawUpdateMessageHidesURLCredentials(t *testing.T) {
	tests := []struct{ name, line, want string }{
		{"user and password", "Status code: 404 for https://user:pw@repo.example/x (IP: 192.0.2.1)", "Status code: 404 for https://***@repo.example/x (IP: 192.0.2.1)"},
		{"at sign in password", "https://user:p@w@repo.example/x", "https://***@repo.example/x"},
		{"user only", "https://user@repo.example/x", "https://***@repo.example/x"},
		{"slash in password", "https://user:pa/ss@repo.example/x", "https://***@repo.example/x"},
		{"slash and at sign in password", "https://user:p@ss/word@repo.example/x", "https://***@repo.example/x"},
		{"question mark in password", "https://user:pa?ss@repo.example/x", "https://***@***"},
		{"hash in password", "https://user:pa#ss@repo.example/x", "https://***@***"},
		{"port and at sign in query", "https://repo.example:8443/x?token=abc@def", "https://***@***"},
		{"query", "Status code: 403 for https://repo.example/x?token=SECRET&sig=abc (IP: 192.0.2.1)", "Status code: 403 for https://repo.example/x?*** (IP: 192.0.2.1)"},
		{"fragment", "https://repo.example/x#access_token=SECRET", "https://repo.example/x#***"},
		{"query and fragment", "https://repo.example/x?a=SECRET#frag", "https://repo.example/x?***"},
		{"credentials and query", "https://user:pw@repo.example/x?token=SECRET", "https://***@repo.example/x?***"},
		{"at sign in query", "https://repo.example/x?mail=a@example.com", "https://repo.example/x?***"},
		{"url in query", "https://repo.example/x?next=https://user:pw@other.example/y", "https://repo.example/x?***"},
		{"several urls", "https://u:p@a.example/x?t=1 then https://b.example/y?k=v and https://c.example/z", "https://***@a.example/x?*** then https://b.example/y?*** and https://c.example/z"},
		{"urls without space", "https://u:p@a.example/x,https://v:q@b.example/y", "https://***@b.example/y"},
		{"prefixed scheme", "rest:https://user:pass@repo.example/x", "rest:https://***@repo.example/x"},
		{"no credentials", "https://repo.example/pkg@1/x", "https://repo.example/pkg@1/x"},
		{"port without credentials", "https://repo.example:8443/pkg/x", "https://repo.example:8443/pkg/x"},
		{"email without scheme", "Error: mail alice@example.com failed", "Error: mail alice@example.com failed"},
		{"user at host without scheme", "Error: cannot reach user@host", "Error: cannot reach user@host"},
		{"credentials without scheme", "Error: user:pw@host rejected ? #1", "Error: user:pw@host rejected ? #1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rawUpdateMessage(secupdate.Report{Lines: []string{tt.line}}).Body; got != tt.want {
				t.Errorf("Body = %q, want %q", got, tt.want)
			}
		})
	}
}

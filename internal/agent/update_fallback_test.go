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

func TestRawUpdateMessageRedactsURLs(t *testing.T) {
	tests := []struct{ name, line, want string }{
		{"user and password", "Status code: 404 for https://user:pw@repo.example/x (IP: 192.0.2.1)", "Status code: 404 for https://***@repo.example/*** (IP: 192.0.2.1)"},
		{"at sign in password", "https://user:p@w@repo.example/x", "https://***@repo.example/***"},
		{"slash in password", "https://user:p/w@repo.example/x", "https://***"},
		{"digits before slash in password", "https://user:12/w@repo.example/x", "https://***"},
		{"question mark in password", "https://user:12?w@repo.example/x", "https://***"},
		{"token in query", "https://repo.example/el10?token=SECRET", "https://repo.example/***"},
		{"token in query without path", "https://repo.example?token=SECRET", "https://repo.example/***"},
		{"token in path", "https://repo.example:8443/SECRET/el10/", "https://repo.example:8443/***"},
		{"token in fragment", "https://repo.example#SECRET", "https://repo.example/***"},
		{"token as port", "https://repo.example:SECRET/x", "https://***"},
		{"ipv6 host", "https://user:pw@[2001:db8::1]:8443/x", "https://***@[2001:db8::1]:8443/***"},
		{"two urls", "http://a.example/x http://u:p@b.example/y", "http://a.example/*** http://***@b.example/***"},
		{"joined urls", "http://a.example,http://u:p@b.example/y", "http://***"},
		{"quoted host only", `Get "https://repo.example": dial tcp`, `Get "https://repo.example": dial tcp`},
		{"root path", "https://repo.example/", "https://repo.example/"},
		{"no url", "Cannot download repodata/repomd.xml: user@host", "Cannot download repodata/repomd.xml: user@host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rawUpdateMessage(secupdate.Report{Lines: []string{tt.line}}).Body; got != tt.want {
				t.Errorf("Body = %q, want %q", got, tt.want)
			}
		})
	}
}

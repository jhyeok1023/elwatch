package agent

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

const unknownHost = "알 수 없음"

const unknownKey = "확인 불가"

// maxRawSSHRunes bounds the sshd message copied into an alert. It matches
// sshd's own 1024-byte log buffer, so genuine messages are not cut and the
// client address at their end stays visible.
const maxRawSSHRunes = 1024

// maxRawUnitFailureRunes bounds the systemd message copied into an alert.
const maxRawUnitFailureRunes = 1024

var (
	// urlRE matches a URL from the end of its scheme up to the next space.
	urlRE = regexp.MustCompile(`://\S*`)
	// urlHostRE splits the part of a URL after its scheme into userinfo, host
	// with an optional port, and the rest. The userinfo is greedy because an
	// unescaped password may itself contain an at sign.
	urlHostRE = regexp.MustCompile(`\A([^/?#]*@)?((?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?)(.*)\z`)
	// urlEndRE matches what may follow a URL without a path or query, such as
	// a closing quote.
	urlEndRE = regexp.MustCompile(`\A/?["'<>()\[\],.:;]*\z`)
)

// redactURLs reduces every URL in s to its scheme and host, because userinfo,
// path and query may each hold a secret.
func redactURLs(s string) string {
	return urlRE.ReplaceAllStringFunc(s, func(u string) string {
		const hidden = "***"
		m := urlHostRE.FindStringSubmatch(strings.TrimPrefix(u, "://"))
		if m == nil {
			return "://" + hidden
		}
		userinfo, host, rest := m[1], m[2], m[3]
		if userinfo != "" {
			userinfo = hidden + "@"
		}
		switch {
		case urlEndRE.MatchString(rest):
			return "://" + userinfo + host + rest
		// An at sign here may end a password that contains a slash, in which
		// case host is part of the credentials.
		case !strings.ContainsAny(rest[:1], "/?#") || strings.Contains(rest, "@"):
			return "://" + hidden
		default:
			return "://" + userinfo + host + "/" + hidden
		}
	})
}

func sshMessage(ev sshlogin.Event) notify.Message {
	host := ev.Host
	if host == "" {
		host = unknownHost
	}
	sev := notify.SeverityInfo
	if ev.User == "root" {
		sev = notify.SeverityWarning
	}
	fields := []notify.Field{
		{Name: "호스트", Value: host, Short: true},
		{Name: "사용자", Value: ev.User, Short: true},
		{Name: "인증 방식", Value: ev.Method, Short: true, Literal: true},
		{Name: "접속 주소", Value: netip.AddrPortFrom(ev.Addr, ev.Port).String(), Literal: true},
	}
	if ev.Method == "publickey" {
		fields = append(fields, keyField(ev.KeyFingerprint))
	}
	return notify.Message{
		Title:    "SSH 로그인",
		Severity: sev,
		Fields:   fields,
		Time:     ev.Time,
	}
}

func keyField(fp string) notify.Field {
	if fp == "" {
		return notify.Field{Name: "키 fingerprint", Value: unknownKey}
	}
	return notify.Field{Name: "키 fingerprint", Value: fp, Literal: true}
}

// rawSSHMessage reports a login whose message could not be parsed. The source
// of e must already be verified.
func rawSSHMessage(e journal.Entry) notify.Message {
	host := journal.ValidHost(e.Fields["_HOSTNAME"])
	if host == "" {
		host = unknownHost
	}
	return notify.Message{
		Title:        "SSH 로그인 알림: 형식 확인 필요",
		Severity:     notify.SeverityWarning,
		Fields:       []notify.Field{{Name: "호스트", Value: host, Short: true}},
		Body:         truncateRunes(journal.Sanitize(e.Fields["MESSAGE"]), maxRawSSHRunes),
		Preformatted: true,
		Time:         e.Realtime,
	}
}

func unitFailureMessage(ev unitfail.Event) notify.Message {
	host := ev.Host
	if host == "" {
		host = unknownHost
	}
	return notify.Message{
		Title:    "systemd 유닛 실패",
		Severity: notify.SeverityWarning,
		Fields: []notify.Field{
			{Name: "호스트", Value: host, Short: true},
			{Name: "유닛", Value: ev.Unit, Short: true, Literal: true},
			{Name: "결과", Value: ev.Result, Short: true, Literal: true},
		},
		Time: ev.Time,
	}
}

// rawUnitFailureMessage reports a unit failure whose fields could not be
// validated. The source of e must already be verified.
func rawUnitFailureMessage(e journal.Entry) notify.Message {
	host := journal.ValidHost(e.Fields["_HOSTNAME"])
	if host == "" {
		host = unknownHost
	}
	return notify.Message{
		Title:        "유닛 실패 알림: 형식 확인 필요",
		Severity:     notify.SeverityWarning,
		Fields:       []notify.Field{{Name: "호스트", Value: host, Short: true}},
		Body:         truncateRunes(journal.Sanitize(e.Fields["MESSAGE"]), maxRawUnitFailureRunes),
		Preformatted: true,
		Time:         e.Realtime,
	}
}

// truncateRunes shortens s to at most limit runes, ending with an ellipsis if
// anything was cut.
func truncateRunes(s string, limit int) string {
	rs := []rune(s)
	if len(rs) <= limit {
		return s
	}
	return string(rs[:limit-1]) + "…"
}

func updateMessage(r secupdate.Report, pkgs []secupdate.Package) notify.Message {
	return notify.Message{
		Title:    fmt.Sprintf("보안 업데이트 %d개", len(pkgs)),
		Severity: notify.SeverityWarning,
		Fields:   reportFields(r),
		Sections: packageSections(pkgs),
		Time:     r.End,
	}
}

// packageSections groups pkgs by dnf table section, in order of first
// appearance.
func packageSections(pkgs []secupdate.Package) []notify.Section {
	var sections []notify.Section
	index := make(map[string]int)
	for _, p := range pkgs {
		i, ok := index[p.Section]
		if !ok {
			i = len(sections)
			index[p.Section] = i
			sections = append(sections, notify.Section{Title: p.Section})
		}
		sections[i].Items = append(sections[i].Items, notify.Item{Name: p.Name, Value: p.Version, Note: p.Arch})
	}
	return sections
}

// rawUpdateMessage reports dnf output that could not be parsed. URLs are
// redacted because dnf errors can quote a repository's full base URL.
func rawUpdateMessage(r secupdate.Report) notify.Message {
	return notify.Message{
		Title:        "보안 업데이트 알림: 형식 확인 필요",
		Severity:     notify.SeverityWarning,
		Fields:       reportFields(r),
		Body:         redactURLs(strings.Join(r.Lines, "\n")),
		Preformatted: true,
		Time:         r.End,
	}
}

func reportFields(r secupdate.Report) []notify.Field {
	host := r.Host
	if host == "" {
		host = unknownHost
	}
	fields := []notify.Field{{Name: "호스트", Value: host, Short: true}}
	if r.Truncated {
		fields = append(fields, notify.Field{Name: "잘림", Value: "예", Short: true})
	}
	return fields
}

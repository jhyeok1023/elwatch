package agent

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
)

const unknownHost = "알 수 없음"

func sshMessage(ev sshlogin.Event) notify.Message {
	host := ev.Host
	if host == "" {
		host = unknownHost
	}
	sev := notify.SeverityInfo
	if ev.User == "root" {
		sev = notify.SeverityWarning
	}
	return notify.Message{
		Title:    "SSH 로그인",
		Severity: sev,
		Fields: []notify.Field{
			{Name: "호스트", Value: host},
			{Name: "사용자", Value: ev.User},
			{Name: "접속 주소", Value: netip.AddrPortFrom(ev.Addr, ev.Port).String()},
			{Name: "인증 방식", Value: ev.Method},
		},
		Time: ev.Time,
	}
}

func updateMessage(r secupdate.Report, pkgs []secupdate.Package) notify.Message {
	lines := make([]string, len(pkgs))
	for i, p := range pkgs {
		lines[i] = fmt.Sprintf("%s %s (%s, %s)", p.Name, p.Version, p.Arch, p.Section)
	}
	return notify.Message{
		Title:    fmt.Sprintf("보안 업데이트 %d개", len(pkgs)),
		Severity: notify.SeverityWarning,
		Fields:   reportFields(r),
		Body:     strings.Join(lines, "\n"),
		Time:     r.End,
	}
}

func rawUpdateMessage(r secupdate.Report) notify.Message {
	return notify.Message{
		Title:    "보안 업데이트 알림 (형식 확인 필요)",
		Severity: notify.SeverityWarning,
		Fields:   reportFields(r),
		Body:     strings.Join(r.Lines, "\n"),
		Time:     r.End,
	}
}

func reportFields(r secupdate.Report) []notify.Field {
	host := r.Host
	if host == "" {
		host = unknownHost
	}
	fields := []notify.Field{{Name: "호스트", Value: host}}
	if r.Truncated {
		fields = append(fields, notify.Field{Name: "잘림", Value: "예"})
	}
	return fields
}

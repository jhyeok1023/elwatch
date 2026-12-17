package unitfail

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

var t0 = time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)

func failureEntry(mutate func(f map[string]string)) journal.Entry {
	f := map[string]string{
		"MESSAGE":       "nginx.service: Failed with result 'exit-code'.",
		"MESSAGE_ID":    failureMessageID,
		"UNIT":          "nginx.service",
		"UNIT_RESULT":   "exit-code",
		"INVOCATION_ID": "0123456789abcdef0123456789abcdef",
		"_PID":          "1",
		"_UID":          "0",
		"_COMM":         "systemd",
		"_SYSTEMD_UNIT": "init.scope",
		"_TRANSPORT":    "journal",
		"_HOSTNAME":     "odyssey",
	}
	if mutate != nil {
		mutate(f)
	}
	return journal.Entry{Fields: f, Realtime: t0, Cursor: "c1"}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(f map[string]string)
		want   Event
	}{
		{
			name: "plain service",
			want: Event{Unit: "nginx.service", Result: "exit-code", Host: "odyssey", Time: t0},
		},
		{
			name:   "template instance",
			mutate: func(f map[string]string) { f["UNIT"] = "getty@tty1.service" },
			want:   Event{Unit: "getty@tty1.service", Result: "exit-code", Host: "odyssey", Time: t0},
		},
		{
			name:   "escaped device",
			mutate: func(f map[string]string) { f["UNIT"] = `dev-disk-by\x2duuid-abc.device` },
			want:   Event{Unit: `dev-disk-by\x2duuid-abc.device`, Result: "exit-code", Host: "odyssey", Time: t0},
		},
		{
			name:   "hyphenated result",
			mutate: func(f map[string]string) { f["UNIT_RESULT"] = "start-limit-hit" },
			want:   Event{Unit: "nginx.service", Result: "start-limit-hit", Host: "odyssey", Time: t0},
		},
		{
			name:   "invalid host",
			mutate: func(f map[string]string) { f["_HOSTNAME"] = "web*01" },
			want:   Event{Unit: "nginx.service", Result: "exit-code", Time: t0},
		},
		{
			name:   "missing host",
			mutate: func(f map[string]string) { delete(f, "_HOSTNAME") },
			want:   Event{Unit: "nginx.service", Result: "exit-code", Time: t0},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := NewParser(DefaultConfig()).Parse(failureEntry(tt.mutate))
			if err != nil || !ok {
				t.Fatalf("Parse = %+v, %v, %v; want an event", got, ok, err)
			}
			if got != tt.want {
				t.Errorf("event = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseIgnoresOtherEntries(t *testing.T) {
	tests := map[string]func(f map[string]string){
		"other message id": func(f map[string]string) { f["MESSAGE_ID"] = "be02cf6855d2428ba40df7e9d022f03d" },
		"no message id":    func(f map[string]string) { delete(f, "MESSAGE_ID") },
		"other id from untrusted source": func(f map[string]string) {
			f["MESSAGE_ID"] = "00000000000000000000000000000000"
			f["_UID"] = "1000"
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok, err := NewParser(DefaultConfig()).Parse(failureEntry(mutate))
			if err != nil || ok || got != (Event{}) {
				t.Errorf("Parse = %+v, %v, %v; want zero, false, nil", got, ok, err)
			}
		})
	}
}

func TestParseUntrustedSource(t *testing.T) {
	const secret = "secret-message-body"
	tests := map[string]func(f map[string]string){
		"pid":            func(f map[string]string) { f["_PID"] = "4242" },
		"missing pid":    func(f map[string]string) { delete(f, "_PID") },
		"uid":            func(f map[string]string) { f["_UID"] = "1000" },
		"comm":           func(f map[string]string) { f["_COMM"] = "logger" },
		"unit":           func(f map[string]string) { f["_SYSTEMD_UNIT"] = "user@1000.service" },
		"transport":      func(f map[string]string) { f["_TRANSPORT"] = "syslog" },
		"stdout":         func(f map[string]string) { f["_TRANSPORT"] = "stdout" },
		"all spoofed":    func(f map[string]string) { f["_PID"], f["_UID"], f["_COMM"] = "9", "1", "x" },
		"comm lookalike": func(f map[string]string) { f["_COMM"] = "systemd-user" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			e := failureEntry(func(f map[string]string) {
				mutate(f)
				f["MESSAGE"] = secret
			})
			_, ok, err := NewParser(DefaultConfig()).Parse(e)
			if ok || !errors.Is(err, ErrUntrustedSource) {
				t.Fatalf("Parse ok=%v err=%v, want ErrUntrustedSource", ok, err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error %q contains the message", err)
			}
		})
	}
}

func TestParseMalformed(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(f map[string]string)
	}{
		{"empty unit", func(f map[string]string) { f["UNIT"] = "" }},
		{"missing unit", func(f map[string]string) { delete(f, "UNIT") }},
		{"too long unit", func(f map[string]string) { f["UNIT"] = strings.Repeat("a", 256-len(".service")) + ".service" }},
		{"space", func(f map[string]string) { f["UNIT"] = "a b.service" }},
		{"newline", func(f map[string]string) { f["UNIT"] = "a\nb.service" }},
		{"trailing newline", func(f map[string]string) { f["UNIT"] = "a.service\n" }},
		{"slash", func(f map[string]string) { f["UNIT"] = "a/b.service" }},
		{"non ascii", func(f map[string]string) { f["UNIT"] = "é.service" }},
		{"markdown", func(f map[string]string) { f["UNIT"] = "[x](http://e).service" }},
		{"no suffix", func(f map[string]string) { f["UNIT"] = "nginx" }},
		{"unknown suffix", func(f map[string]string) { f["UNIT"] = "nginx.conf" }},
		{"two at signs", func(f map[string]string) { f["UNIT"] = "a@b@c.service" }},
		{"only suffix", func(f map[string]string) { f["UNIT"] = ".service" }},
		{"empty result", func(f map[string]string) { f["UNIT_RESULT"] = "" }},
		{"missing result", func(f map[string]string) { delete(f, "UNIT_RESULT") }},
		{"upper result", func(f map[string]string) { f["UNIT_RESULT"] = "Exit-Code" }},
		{"result with space", func(f map[string]string) { f["UNIT_RESULT"] = "exit code" }},
		{"result with quote", func(f map[string]string) { f["UNIT_RESULT"] = "x'" }},
		{"long result", func(f map[string]string) { f["UNIT_RESULT"] = strings.Repeat("a", 33) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ok, err := NewParser(DefaultConfig()).Parse(failureEntry(tt.mutate))
			if ok || !errors.Is(err, ErrMalformed) {
				t.Errorf("Parse ok=%v err=%v, want ErrMalformed", ok, err)
			}
		})
	}
}

func TestParseBoundaryLengths(t *testing.T) {
	long := strings.Repeat("a", 255-len(".service")) + ".service"
	e := failureEntry(func(f map[string]string) {
		f["UNIT"] = long
		f["UNIT_RESULT"] = strings.Repeat("a", 32)
	})
	if _, ok, err := NewParser(DefaultConfig()).Parse(e); err != nil || !ok {
		t.Errorf("Parse ok=%v err=%v, want an event", ok, err)
	}
}

func TestParseIgnore(t *testing.T) {
	p := NewParser(Config{Ignore: []string{"nginx.service", "getty@tty1.service"}})
	tests := []struct {
		unit string
		want bool
	}{
		{"nginx.service", false},
		{"getty@tty1.service", false},
		{"getty@tty2.service", true},
		{"nginx.socket", true},
		{"Nginx.service", true},
	}
	for _, tt := range tests {
		e := failureEntry(func(f map[string]string) { f["UNIT"] = tt.unit })
		_, ok, err := p.Parse(e)
		if err != nil || ok != tt.want {
			t.Errorf("Parse(%q) ok=%v err=%v, want ok=%v", tt.unit, ok, err, tt.want)
		}
	}
}

func TestParseIgnoredUnitStillValidated(t *testing.T) {
	p := NewParser(Config{Ignore: []string{"nginx.service"}})
	e := failureEntry(func(f map[string]string) { f["_UID"] = "1000" })
	if _, _, err := p.Parse(e); !errors.Is(err, ErrUntrustedSource) {
		t.Errorf("err = %v, want ErrUntrustedSource", err)
	}
}

func TestNewParserCopiesConfig(t *testing.T) {
	ignore := []string{"nginx.service"}
	p := NewParser(Config{Ignore: ignore})
	ignore[0] = "other.service"
	if _, ok, _ := p.Parse(failureEntry(nil)); ok {
		t.Error("parser followed later changes to the config")
	}
}

func TestCheckUnitName(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"a.service", true},
		{"a-b_c.d:e.timer", true},
		{"getty@tty1.service", true},
		{"-.slice", true},
		{`a\x2db.mount`, true},
		{"", false},
		{".service", false},
		{"@.service.x", false},
		{"getty@.service", false},
		{"@.service", false},
		{"@tty1.service", false},
		{"a@b@c.service", false},
		{"a@@.service", false},
		{"a b.service", false},
		{"a.Service", false},
	}
	for _, tt := range tests {
		if err := CheckUnitName(tt.name); (err == nil) != tt.ok {
			t.Errorf("CheckUnitName(%q) = %v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}

package agent

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

func failureEntry(cursor, unit string, at time.Time) journal.Entry {
	return journal.Entry{
		Cursor:   cursor,
		Realtime: at,
		Fields: map[string]string{
			"MESSAGE":       unit + ": Failed with result 'exit-code'.",
			"MESSAGE_ID":    "d9b373ed55a64feb8242e02dbe79a49c",
			"UNIT":          unit,
			"UNIT_RESULT":   "exit-code",
			"INVOCATION_ID": invID,
			"_PID":          "1",
			"_UID":          "0",
			"_COMM":         "systemd",
			"_SYSTEMD_UNIT": "init.scope",
			"_TRANSPORT":    "journal",
			"_HOSTNAME":     "odyssey",
		},
	}
}

func unitsOf(msgs []notify.Message) []string {
	var units []string
	for _, m := range msgs {
		for _, f := range m.Fields {
			if f.Name == "유닛" {
				units = append(units, f.Value)
			}
		}
	}
	return units
}

func runFailures(t *testing.T, entries []journal.Entry) *harness {
	t.Helper()
	h := newHarness(t, entries, WithTickInterval(time.Millisecond))
	last := entries[len(entries)-1].Cursor
	h.run(t, func() bool {
		saved := h.store.Saved()
		return len(saved) > 0 && saved[len(saved)-1] == last
	})
	return h
}

func TestUnitFailureNotified(t *testing.T) {
	h := runFailures(t, []journal.Entry{failureEntry("c1", "nginx.service", t0)})

	want := notify.Message{
		Title:    "systemd 유닛 실패",
		Severity: notify.SeverityWarning,
		Fields: []notify.Field{
			{Name: "호스트", Value: "odyssey", Short: true},
			{Name: "유닛", Value: "nginx.service", Short: true, Literal: true},
			{Name: "결과", Value: "exit-code", Short: true, Literal: true},
		},
		Time: t0,
	}
	if msgs := h.notifier.Messages(); !reflect.DeepEqual(msgs, []notify.Message{want}) {
		t.Errorf("messages = %+v, want [%+v]", msgs, want)
	}
	if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1"}) {
		t.Errorf("saved = %v, want [c1]", got)
	}
}

func TestUnitFailureInvalidHost(t *testing.T) {
	e := failureEntry("c1", "nginx.service", t0)
	e.Fields["_HOSTNAME"] = "web*01"
	h := runFailures(t, []journal.Entry{e})

	msgs := h.notifier.Messages()
	if len(msgs) != 1 || fieldMap(msgs[0])["호스트"] != unknownHost {
		t.Errorf("messages = %+v, want one with unknown host", msgs)
	}
}

func TestUnitFailureSpoofedNotNotified(t *testing.T) {
	e := failureEntry("c1", "nginx.service", t0)
	e.Fields["_UID"] = "1000"
	e.Fields["MESSAGE"] = "attacker-controlled"
	h := runFailures(t, []journal.Entry{e})

	if n := len(h.notifier.Messages()); n != 0 {
		t.Errorf("got %d messages, want 0", n)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, "possible spoofed unit failure log") {
		t.Errorf("logs = %q, want a spoofing warning", logs)
	}
	if strings.Contains(logs, "attacker-controlled") {
		t.Errorf("logs contain the spoofed message: %q", logs)
	}
}

func TestUnitFailureMalformedSendsRawMessage(t *testing.T) {
	e := failureEntry("c1", "bad unit.service", t0)
	e.Fields["MESSAGE"] = "bad unit.service: Failed with result 'exit-code'.\x1b[31m"
	h := runFailures(t, []journal.Entry{e})

	want := notify.Message{
		Title:        "유닛 실패 알림: 형식 확인 필요",
		Severity:     notify.SeverityWarning,
		Fields:       []notify.Field{{Name: "호스트", Value: "odyssey", Short: true}},
		Body:         "bad unit.service: Failed with result 'exit-code'.�[31m",
		Preformatted: true,
		Time:         t0,
	}
	if msgs := h.notifier.Messages(); !reflect.DeepEqual(msgs, []notify.Message{want}) {
		t.Errorf("messages = %+v, want [%+v]", msgs, want)
	}
	if logs := h.logs.String(); !strings.Contains(logs, "malformed unit failure log") {
		t.Errorf("logs = %q, want a malformed warning", logs)
	}
}

func TestUnitFailureMalformedNotSuppressed(t *testing.T) {
	e1 := failureEntry("c1", "bad unit.service", t0)
	e2 := failureEntry("c2", "bad unit.service", t0.Add(time.Minute))
	h := runFailures(t, []journal.Entry{e1, e2})

	if n := len(h.notifier.Messages()); n != 2 {
		t.Errorf("got %d messages, want 2", n)
	}
}

func TestUnitFailureSuppression(t *testing.T) {
	tests := []struct {
		name      string
		second    time.Duration
		notified  bool
		secondOne string
	}{
		{name: "immediately", second: 0},
		{name: "within interval", second: 9*time.Minute + 59*time.Second},
		{name: "exactly at interval", second: unitFailureInterval, notified: true},
		{name: "after interval", second: 11 * time.Minute, notified: true},
		{name: "clock set back", second: -time.Second, notified: true},
		{name: "different unit", second: time.Minute, notified: true, secondOne: "sshd.service"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			second := "nginx.service"
			if tt.secondOne != "" {
				second = tt.secondOne
			}
			h := runFailures(t, []journal.Entry{
				failureEntry("c1", "nginx.service", t0),
				failureEntry("c2", second, t0.Add(tt.second)),
			})

			wantMsgs := 1
			if tt.notified {
				wantMsgs = 2
			}
			if n := len(h.notifier.Messages()); n != wantMsgs {
				t.Errorf("got %d messages, want %d", n, wantMsgs)
			}
			if got := strings.Contains(h.logs.String(), "unit failure suppressed"); got == tt.notified {
				t.Errorf("suppression logged = %v, want %v", got, !tt.notified)
			}
			if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1", "c2"}) {
				t.Errorf("saved = %v, want [c1 c2]", got)
			}
		})
	}
}

func TestUnitFailureSuppressionIsPerWindowStart(t *testing.T) {
	h := runFailures(t, []journal.Entry{
		failureEntry("c1", "nginx.service", t0),
		failureEntry("c2", "nginx.service", t0.Add(6*time.Minute)),
		failureEntry("c3", "nginx.service", t0.Add(12*time.Minute)),
	})

	if got := unitsOf(h.notifier.Messages()); len(got) != 2 {
		t.Errorf("notified %v, want 2 messages", got)
	}
}

func TestUnitFailureIgnoredUnit(t *testing.T) {
	h := newHarness(t, []journal.Entry{
		failureEntry("c1", "nginx.service", t0),
		failureEntry("c2", "sshd.service", t0),
	})
	h.agent.units = unitfail.NewParser(unitfail.Config{Ignore: []string{"nginx.service"}})
	h.run(t, func() bool { return slices.Contains(h.store.Saved(), "c2") })

	if got := unitsOf(h.notifier.Messages()); !reflect.DeepEqual(got, []string{"sshd.service"}) {
		t.Errorf("notified units = %v, want [sshd.service]", got)
	}
}

func TestUnitFailureOtherMessageIDIgnored(t *testing.T) {
	e := failureEntry("c1", "nginx.service", t0)
	e.Fields["MESSAGE_ID"] = "be02cf6855d2428ba40df7e9d022f03d"
	h := runFailures(t, []journal.Entry{e})

	if n := len(h.notifier.Messages()); n != 0 {
		t.Errorf("got %d messages, want 0", n)
	}
}

func TestRecordFailurePrunesExpiredRecords(t *testing.T) {
	a := &Agent{failedUnits: map[string]time.Time{
		"expired.service":  t0,
		"boundary.service": t0.Add(time.Second),
		"recent.service":   t0.Add(2 * time.Second),
		"future.service":   t0.Add(time.Hour),
	}}
	now := t0.Add(unitFailureInterval + time.Second)
	a.recordFailure(unitfail.Event{Unit: "new.service", Time: now})

	want := map[string]time.Time{
		"recent.service": t0.Add(2 * time.Second),
		"future.service": t0.Add(time.Hour),
		"new.service":    now,
	}
	if !reflect.DeepEqual(a.failedUnits, want) {
		t.Errorf("failedUnits = %v, want %v", a.failedUnits, want)
	}
}

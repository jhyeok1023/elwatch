package secupdate

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

const (
	idA = "0123456789abcdef0123456789abcdef"
	idB = "fedcba9876543210fedcba9876543210"
)

var t0 = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

func entry(unit, uid, id, msg string, at time.Time) journal.Entry {
	f := map[string]string{
		"_SYSTEMD_UNIT": unit,
		"_UID":          uid,
		"_COMM":         "dnf-automatic",
		"_TRANSPORT":    "stdout",
		"MESSAGE":       msg,
		"_HOSTNAME":     "host1",
	}
	if id != "" {
		f["_SYSTEMD_INVOCATION_ID"] = id
	}
	return journal.Entry{Fields: f, Realtime: at}
}

func good(id, msg string, at time.Time) journal.Entry {
	return entry("dnf-automatic-notifyonly.service", "0", id, msg, at)
}

func with(e journal.Entry, key, value string) journal.Entry {
	fields := make(map[string]string, len(e.Fields))
	for k, v := range e.Fields {
		fields[k] = v
	}
	fields[key] = value
	e.Fields = fields
	return e
}

// finished returns PID 1's "Deactivated successfully" entry for an invocation.
func finished(unit, id string, at time.Time) journal.Entry {
	return journal.Entry{Fields: map[string]string{
		"_SYSTEMD_UNIT": "init.scope",
		"_PID":          "1",
		"_UID":          "0",
		"_COMM":         "systemd",
		"UNIT":          unit,
		"INVOCATION_ID": id,
		"MESSAGE_ID":    "7ad2d189f7e94e70a38c781354912448",
		"MESSAGE":       unit + ": Deactivated successfully.",
	}, Realtime: at}
}

func newCollector(t *testing.T, mod func(*Config)) *Collector {
	t.Helper()
	cfg := DefaultConfig()
	if mod != nil {
		mod(&cfg)
	}
	c, err := NewCollector(cfg)
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	return c
}

// mustAdd adds e as if it were received at its journal timestamp.
func mustAdd(t *testing.T, c *Collector, e journal.Entry) {
	t.Helper()
	c.now = func() time.Time { return e.Realtime }
	ok, err := c.Add(e)
	if !ok || err != nil {
		t.Fatalf("Add = %v, %v; want true, nil", ok, err)
	}
}

func TestNewCollectorValidation(t *testing.T) {
	tests := []struct {
		name string
		mod  func(*Config)
	}{
		{"no units", func(c *Config) { c.Units = nil }},
		{"empty unit", func(c *Config) { c.Units = []string{""} }},
		{"zero idle", func(c *Config) { c.IdleTimeout = 0 }},
		{"negative end grace", func(c *Config) { c.EndGrace = -time.Nanosecond }},
		{"zero lines", func(c *Config) { c.MaxLines = 0 }},
		{"zero bytes", func(c *Config) { c.MaxBytes = 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.mod(&cfg)
			if _, err := NewCollector(cfg); err == nil {
				t.Error("NewCollector succeeded, want error")
			}
		})
	}
}

func TestInterleavedInvocations(t *testing.T) {
	c := newCollector(t, nil)
	mustAdd(t, c, good(idA, "a1", t0))
	mustAdd(t, c, good(idB, "b1", t0.Add(time.Second)))
	mustAdd(t, c, good(idA, "a2", t0.Add(2*time.Second)))
	mustAdd(t, c, good(idB, "b2", t0.Add(3*time.Second)))

	a, ok := c.Flush(idA)
	if !ok {
		t.Fatal("Flush(idA) not found")
	}
	want := Report{
		InvocationID: idA,
		Unit:         "dnf-automatic-notifyonly.service",
		Host:         "host1",
		Lines:        []string{"a1", "a2"},
		Start:        t0,
		End:          t0.Add(2 * time.Second),
	}
	if !reflect.DeepEqual(a, want) {
		t.Errorf("report A = %+v, want %+v", a, want)
	}
	b, _ := c.Flush(idB)
	if !reflect.DeepEqual(b.Lines, []string{"b1", "b2"}) {
		t.Errorf("report B lines = %q", b.Lines)
	}
}

func TestUntrustedSource(t *testing.T) {
	unit := "dnf-automatic-notifyonly.service"
	tests := []struct {
		name string
		e    journal.Entry
	}{
		{"non-root uid", entry(unit, "1000", idA, "x", t0)},
		{"missing uid", entry(unit, "", idA, "x", t0)},
		{"missing invocation id", entry(unit, "0", "", "x", t0)},
		{"short invocation id", entry(unit, "0", "abc", "x", t0)},
		{"uppercase invocation id", entry(unit, "0", strings.ToUpper(idA), "x", t0)},
		{"non-hex invocation id", entry(unit, "0", strings.Repeat("g", 32), "x", t0)},
		{"other comm", with(entry(unit, "0", idA, "x", t0), "_COMM", "python3")},
		{"syslog transport", with(entry(unit, "0", idA, "x", t0), "_TRANSPORT", "syslog")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector(t, nil)
			ok, err := c.Add(tt.e)
			if ok || !errors.Is(err, ErrUntrustedSource) {
				t.Errorf("Add = %v, %v; want false, ErrUntrustedSource", ok, err)
			}
			if got := c.Ready(t0.Add(time.Hour)); len(got) != 0 {
				t.Errorf("rejected entry buffered: %+v", got)
			}
		})
	}
}

func TestInvocationIDReusedAcrossUnits(t *testing.T) {
	c := newCollector(t, func(c *Config) { c.Units = []string{"a.service", "b.service"} })
	mustAdd(t, c, entry("a.service", "0", idA, "x", t0))
	_, err := c.Add(entry("b.service", "0", idA, "y", t0))
	if !errors.Is(err, ErrUntrustedSource) {
		t.Errorf("err = %v, want ErrUntrustedSource", err)
	}
}

func TestOtherUnitsIgnored(t *testing.T) {
	c := newCollector(t, nil)
	for _, e := range []journal.Entry{
		entry("sshd.service", "0", idA, "x", t0),
		entry("sshd.service", "1000", "", "x", t0),
		entry("", "0", idA, "x", t0),
	} {
		if ok, err := c.Add(e); ok || err != nil {
			t.Errorf("Add = %v, %v; want false, nil", ok, err)
		}
	}
}

func TestMissingMessageIgnored(t *testing.T) {
	c := newCollector(t, nil)
	e := good(idA, "", t0)
	delete(e.Fields, "MESSAGE")
	if ok, err := c.Add(e); ok || err != nil {
		t.Errorf("Add = %v, %v; want false, nil", ok, err)
	}
}

func TestLinesSanitized(t *testing.T) {
	c := newCollector(t, nil)
	mustAdd(t, c, good(idA, "a\tb\x1b[31m\u202ec", t0))
	r, _ := c.Flush(idA)
	if want := "a\tb\ufffd[31m\ufffdc"; len(r.Lines) != 1 || r.Lines[0] != want {
		t.Errorf("Lines = %q, want [%q]", r.Lines, want)
	}
}

func TestHostValidated(t *testing.T) {
	for _, tt := range []struct{ name, host, want string }{
		{"plain", "web-01.example.com", "web-01.example.com"},
		{"line separator", "web\u202801", ""},
		{"bidi override", "web\u202e01", ""},
		{"newline", "web01\n@everyone", ""},
		{"space", "web 01", ""},
		{"empty", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector(t, nil)
			mustAdd(t, c, with(good(idA, "a", t0), "_HOSTNAME", tt.host))
			r, _ := c.Flush(idA)
			if r.Host != tt.want {
				t.Errorf("Host = %q, want %q", r.Host, tt.want)
			}
		})
	}
}

func TestTruncation(t *testing.T) {
	tests := []struct {
		name      string
		mod       func(*Config)
		msgs      []string
		wantLines []string
	}{
		{"within limits", func(c *Config) { c.MaxLines = 2 }, []string{"a", "b"}, []string{"a", "b"}},
		{"max lines", func(c *Config) { c.MaxLines = 2 }, []string{"a", "b", "c", "d"}, []string{"a", "b"}},
		{"exact bytes", func(c *Config) { c.MaxBytes = 4 }, []string{"ab", "cd"}, []string{"ab", "cd"}},
		{"max bytes", func(c *Config) { c.MaxBytes = 4 }, []string{"ab", "cde", "f"}, []string{"ab", "f"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector(t, tt.mod)
			for i, m := range tt.msgs {
				mustAdd(t, c, good(idA, m, t0.Add(time.Duration(i)*time.Second)))
			}
			r, _ := c.Flush(idA)
			if !reflect.DeepEqual(r.Lines, tt.wantLines) {
				t.Errorf("Lines = %q, want %q", r.Lines, tt.wantLines)
			}
			wantTrunc := len(tt.wantLines) != len(tt.msgs)
			if r.Truncated != wantTrunc {
				t.Errorf("Truncated = %v, want %v", r.Truncated, wantTrunc)
			}
			if want := t0.Add(time.Duration(len(tt.msgs)-1) * time.Second); !r.End.Equal(want) {
				t.Errorf("End = %v, want %v (dropped lines still advance End)", r.End, want)
			}
		})
	}
}

func TestReady(t *testing.T) {
	idle := 30 * time.Second
	tests := []struct {
		name string
		now  time.Time
		want int
	}{
		{"before timeout", t0.Add(idle - time.Nanosecond), 0},
		{"exactly timeout", t0.Add(idle), 0},
		{"after timeout", t0.Add(idle + time.Nanosecond), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector(t, func(c *Config) { c.IdleTimeout = idle })
			mustAdd(t, c, good(idA, "x", t0))
			got := c.Ready(tt.now)
			if len(got) != tt.want {
				t.Fatalf("Ready returned %d reports, want %d", len(got), tt.want)
			}
			_, still := c.Flush(idA)
			if still == (tt.want == 1) {
				t.Errorf("after Ready, still buffered = %v", still)
			}
		})
	}
}

func TestExtendIdle(t *testing.T) {
	const idle, blocked = 30 * time.Second, time.Hour
	c := newCollector(t, func(c *Config) { c.IdleTimeout = idle })
	mustAdd(t, c, good(idA, "x", t0))
	c.ExtendIdle(blocked)
	if got := c.Ready(t0.Add(blocked + idle)); len(got) != 0 {
		t.Errorf("Ready = %+v, want none within the extended period", got)
	}
	if got := c.Ready(t0.Add(blocked + idle + time.Nanosecond)); len(got) != 1 {
		t.Errorf("Ready returned %d reports after the extended period, want 1", len(got))
	}
}

func TestReadyOrderAndSelective(t *testing.T) {
	c := newCollector(t, nil)
	mustAdd(t, c, good(idB, "b", t0))
	mustAdd(t, c, good(idA, "a", t0.Add(time.Second)))
	fresh := strings.Repeat("c", 32)
	mustAdd(t, c, good(fresh, "c", t0.Add(time.Minute)))

	got := c.Ready(t0.Add(time.Minute))
	if len(got) != 2 || got[0].InvocationID != idB || got[1].InvocationID != idA {
		t.Fatalf("Ready = %+v, want [B A] ordered by Start", got)
	}
	if _, ok := c.Flush(fresh); !ok {
		t.Error("fresh invocation was expired")
	}
}

func TestFlushUnknown(t *testing.T) {
	c := newCollector(t, nil)
	if r, ok := c.Flush(idA); ok {
		t.Errorf("Flush = %+v, true; want not found", r)
	}
	mustAdd(t, c, good(idA, "x", t0))
	c.Flush(idA)
	if _, ok := c.Flush(idA); ok {
		t.Error("second Flush found removed report")
	}
}

func TestInvocationCap(t *testing.T) {
	c := newCollector(t, nil)
	id := func(i int) string { return fmt.Sprintf("%032x", i+1) }
	for i := 0; i < maxInvocations; i++ {
		mustAdd(t, c, good(id(i), "x", t0))
	}
	ok, err := c.Add(good(id(maxInvocations), "x", t0))
	if ok || !errors.Is(err, ErrTooManyInvocations) {
		t.Fatalf("Add = %v, %v; want false, ErrTooManyInvocations", ok, err)
	}
	mustAdd(t, c, good(id(0), "more", t0))
	if _, ok := c.Flush(id(1)); !ok {
		t.Fatal("Flush failed")
	}
	mustAdd(t, c, good(id(maxInvocations), "x", t0))
}

func TestReadyUsesReceiptTime(t *testing.T) {
	c := newCollector(t, nil)
	received := t0.Add(24 * time.Hour)
	c.now = func() time.Time { return received }
	if ok, err := c.Add(good(idA, "old", t0)); !ok || err != nil {
		t.Fatalf("Add = %v, %v; want true, nil", ok, err)
	}

	if got := c.Ready(received.Add(time.Second)); len(got) != 0 {
		t.Fatalf("Ready right after receipt returned %d reports, want 0", len(got))
	}
	if got := c.Ready(received.Add(time.Minute)); len(got) != 1 {
		t.Fatalf("Ready after idle timeout returned %d reports, want 1", len(got))
	}
}

// addFinished offers PID 1's success message for an invocation as if it were
// received at at.
func addFinished(t *testing.T, c *Collector, id string, at time.Time) {
	t.Helper()
	c.now = func() time.Time { return at }
	if ok, err := c.Add(finished("dnf-automatic-notifyonly.service", id, at)); ok || err != nil {
		t.Fatalf("Add(finished) = %v, %v; want false, nil", ok, err)
	}
}

func TestReadyWaitsEndGraceAfterSuccessMessage(t *testing.T) {
	const grace = 10 * time.Second
	c := newCollector(t, func(c *Config) { c.EndGrace = grace })
	mustAdd(t, c, good(idA, "a", t0))
	mustAdd(t, c, good(idB, "b", t0))
	addFinished(t, c, idA, t0)

	if got := c.Ready(t0.Add(grace - time.Nanosecond)); len(got) != 0 {
		t.Fatalf("Ready before the grace = %+v, want none", got)
	}
	got := c.Ready(t0.Add(grace))
	if len(got) != 1 || got[0].InvocationID != idA {
		t.Fatalf("Ready after the grace = %+v, want only invocation A", got)
	}
}

func TestIdleTimeoutDoesNotCutEndGraceShort(t *testing.T) {
	const grace = 10 * time.Second
	c := newCollector(t, func(c *Config) { c.EndGrace = grace; c.IdleTimeout = 30 * time.Second })
	mustAdd(t, c, good(idA, "a", t0))
	end := t0.Add(time.Minute)
	addFinished(t, c, idA, end)

	if got := c.Ready(end.Add(grace - time.Nanosecond)); len(got) != 0 {
		t.Fatalf("Ready before the grace = %+v, want none", got)
	}
	if got := c.Ready(end.Add(grace)); len(got) != 1 {
		t.Fatalf("Ready after the grace returned %d reports, want 1", len(got))
	}
}

func TestLateLineJoinsFinishedRun(t *testing.T) {
	const grace = 10 * time.Second
	c := newCollector(t, func(c *Config) { c.EndGrace = grace })
	mustAdd(t, c, good(idA, "a1", t0))
	addFinished(t, c, idA, t0.Add(time.Second))
	mustAdd(t, c, good(idA, "a2", t0.Add(2*time.Second)))

	if got := c.Ready(t0.Add(time.Second + grace - time.Nanosecond)); len(got) != 0 {
		t.Fatalf("Ready before the grace = %+v, want none", got)
	}
	got := c.Ready(t0.Add(time.Second + grace))
	if len(got) != 1 || !reflect.DeepEqual(got[0].Lines, []string{"a1", "a2"}) {
		t.Fatalf("Ready = %+v, want one report with both lines", got)
	}
}

func TestLateLineAfterReportDropped(t *testing.T) {
	c := newCollector(t, nil)
	mustAdd(t, c, good(idA, "a1", t0))
	addFinished(t, c, idA, t0)
	now := t0.Add(DefaultConfig().EndGrace)
	if got := c.Ready(now); len(got) != 1 {
		t.Fatalf("Ready = %+v, want 1 report", got)
	}

	c.now = func() time.Time { return now }
	if ok, err := c.Add(good(idA, "late", now)); ok || err != nil {
		t.Errorf("Add(late line) = %v, %v; want false, nil", ok, err)
	}
	if n := c.Len(); n != 0 {
		t.Errorf("Len = %d after the late line, want 0", n)
	}
	if got := c.Ready(now.Add(time.Hour)); len(got) != 0 {
		t.Errorf("Ready = %+v, want none", got)
	}
	addFinished(t, c, idA, now)
	if got := c.Ready(now.Add(time.Hour)); len(got) != 0 {
		t.Errorf("Ready after a late success message = %+v, want none", got)
	}
}

func TestOutputAfterIdleReportStartsNewRun(t *testing.T) {
	c := newCollector(t, nil)
	mustAdd(t, c, good(idA, "a1", t0))
	now := t0.Add(DefaultConfig().IdleTimeout + time.Nanosecond)
	if got := c.Ready(now); len(got) != 1 {
		t.Fatalf("Ready = %+v, want 1 report", got)
	}

	c.now = func() time.Time { return now }
	if ok, err := c.Add(good(idA, "a2", now)); !ok || err != nil {
		t.Errorf("Add(output after idle report) = %v, %v; want true, nil", ok, err)
	}
	addFinished(t, c, idA, now)
	got := c.Ready(now.Add(DefaultConfig().EndGrace))
	if len(got) != 1 || !reflect.DeepEqual(got[0].Lines, []string{"a2"}) {
		t.Errorf("Ready = %+v, want one report with the later output", got)
	}
}

func TestLateLineFromUntrustedSourceStillRejected(t *testing.T) {
	c := newCollector(t, nil)
	mustAdd(t, c, good(idA, "a1", t0))
	addFinished(t, c, idA, t0)
	c.Ready(t0.Add(time.Hour))

	_, err := c.Add(entry("dnf-automatic-notifyonly.service", "1000", idA, "forged", t0))
	if !errors.Is(err, ErrUntrustedSource) {
		t.Errorf("Add = %v, want ErrUntrustedSource", err)
	}
}

func TestReportedInvocationsRemembered(t *testing.T) {
	c := newCollector(t, nil)
	id := func(i int) string { return fmt.Sprintf("%032x", i+1) }
	for i := 0; i <= maxReleased; i++ {
		mustAdd(t, c, good(id(i), "x", t0))
		addFinished(t, c, id(i), t0)
		if got := c.Ready(t0.Add(time.Hour)); len(got) != 1 {
			t.Fatalf("Ready = %+v, want 1 report", got)
		}
	}
	if ok, err := c.Add(good(id(maxReleased), "late", t0)); ok || err != nil {
		t.Errorf("Add to the newest reported run = %v, %v; want false, nil", ok, err)
	}
	if ok, err := c.Add(good(id(0), "again", t0)); !ok || err != nil {
		t.Errorf("Add to the oldest reported run = %v, %v; want it forgotten (true, nil)", ok, err)
	}
}

func TestLenCountsRunInEndGrace(t *testing.T) {
	c := newCollector(t, nil)
	mustAdd(t, c, good(idA, "a", t0))
	addFinished(t, c, idA, t0)
	if got := c.Len(); got != 1 {
		t.Errorf("Len during the grace = %d, want 1", got)
	}
	c.Ready(t0.Add(DefaultConfig().EndGrace))
	if got := c.Len(); got != 0 {
		t.Errorf("Len after the report = %d, want 0", got)
	}
}

func TestExtendIdleExtendsEndGrace(t *testing.T) {
	const grace, blocked = 10 * time.Second, 20 * time.Second
	c := newCollector(t, func(c *Config) { c.EndGrace = grace; c.IdleTimeout = time.Hour })
	mustAdd(t, c, good(idA, "a", t0))
	addFinished(t, c, idA, t0)
	c.ExtendIdle(blocked)
	if got := c.Ready(t0.Add(blocked + grace - time.Nanosecond)); len(got) != 0 {
		t.Fatalf("Ready within the extended grace = %+v, want none", got)
	}
	if got := c.Ready(t0.Add(blocked + grace)); len(got) != 1 {
		t.Fatalf("Ready after the extended grace returned %d reports, want 1", len(got))
	}
}

func TestSuccessMessageChecks(t *testing.T) {
	const unit = "dnf-automatic-notifyonly.service"
	tests := []struct {
		name    string
		e       journal.Entry
		wantErr error
	}{
		{"not pid 1", with(finished(unit, idA, t0), "_PID", "4242"), ErrUntrustedSource},
		{"not root", with(finished(unit, idA, t0), "_UID", "1000"), ErrUntrustedSource},
		{"not systemd", with(finished(unit, idA, t0), "_COMM", "bash"), ErrUntrustedSource},
		{"other unit", finished("sshd.service", idA, t0), nil},
		{"other message", with(finished(unit, idA, t0), "MESSAGE_ID", "39f53479d3a045ac8e11786248231fbf"), nil},
		{"other invocation", finished(unit, idB, t0), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector(t, nil)
			mustAdd(t, c, good(idA, "a", t0))
			ok, err := c.Add(tt.e)
			if ok || !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("Add = %v, %v; want false, %v", ok, err, tt.wantErr)
			}
			if got := c.Ready(t0.Add(DefaultConfig().EndGrace)); len(got) != 0 {
				t.Errorf("Ready = %+v, want none", got)
			}
		})
	}
}

func TestLen(t *testing.T) {
	c := newCollector(t, nil)
	if got := c.Len(); got != 0 {
		t.Fatalf("Len() = %d, want 0", got)
	}
	mustAdd(t, c, good(idA, "a", t0))
	mustAdd(t, c, good(idB, "b", t0))
	mustAdd(t, c, good(idB, "c", t0))
	if got := c.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	c.Flush(idA)
	if got := c.Len(); got != 1 {
		t.Fatalf("Len() after Flush = %d, want 1", got)
	}
}

package restic

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

const (
	unit  = "restic-backup.service"
	invID = "0123456789abcdef0123456789abcdef"
)

var t0 = time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)

// The outputs below were captured from restic 0.20.0 writing to a pipe, with
// stdout and stderr in the order systemd would log them. Paths are shortened.
var (
	backupFirstRun = []string{
		"no parent snapshot found, will read all files",
		"",
		"Files:           4 new,     0 changed,     0 unmodified",
		"Dirs:            8 new,     0 changed,     0 unmodified",
		"Added to the repository: 590.051 KiB (589.037 KiB stored)",
		"",
		"processed 4 files, 585.940 KiB in 0:00",
		"snapshot 50dd7c39 saved",
	}
	backupUnreadable = []string{
		"using parent snapshot 189a4eca",
		"error: open /srv/data/secret: permission denied",
		"",
		"Files:           0 new,     5 changed,     0 unmodified",
		"Dirs:            0 new,     8 changed,     0 unmodified",
		"Added to the repository: 4.492 KiB (2.910 KiB stored)",
		"",
		"processed 5 files, 585.944 KiB in 0:00",
		"snapshot 858000ab saved",
		"Warning: at least one source file could not be read",
	}
	backupWrongPassword = []string{
		"Fatal: wrong password or no key found",
	}
	checkOK = []string{
		"using temporary cache in /tmp/restic-check-cache-1377271171",
		"create exclusive lock for repository",
		"load indexes",
		"check all packs",
		"check snapshots, trees and blobs",
		"[0:00] 100.00%  5 / 5 snapshots",
		"no errors were found",
	}
	checkLocked = []string{
		"using temporary cache in /tmp/restic-check-cache-3062073359",
		"create exclusive lock for repository",
		"repo already locked, waiting up to 0s for the lock",
		"unable to create lock in backend: repository is already locked by PID 6568 on vm by root (UID 0, GID 0)",
		"lock was created at 2026-12-17 08:28:33 (1.446658009s ago)",
		"storage ID 299974bc",
		"the `unlock` command can be used to remove stale locks",
	}
)

func outputEntry(id, msg string) journal.Entry {
	return journal.Entry{
		Realtime: t0,
		Fields: map[string]string{
			"MESSAGE":                msg,
			"_UID":                   "0",
			"_SYSTEMD_UNIT":          unit,
			"_COMM":                  "restic",
			"_TRANSPORT":             "stdout",
			"_SYSTEMD_INVOCATION_ID": id,
			"_HOSTNAME":              "odyssey",
		},
	}
}

func endEntry(id, result string, at time.Time) journal.Entry {
	f := map[string]string{
		"MESSAGE":       unit + ": Deactivated successfully.",
		"MESSAGE_ID":    successMessageID,
		"UNIT":          unit,
		"INVOCATION_ID": id,
		"_PID":          "1",
		"_UID":          "0",
		"_COMM":         "systemd",
		"_SYSTEMD_UNIT": "init.scope",
		"_HOSTNAME":     "odyssey",
	}
	if result != ResultSuccess {
		f["MESSAGE"] = unit + ": Failed with result '" + result + "'."
		f["MESSAGE_ID"] = failureMessageID
		f["UNIT_RESULT"] = result
	}
	return journal.Entry{Realtime: at, Fields: f}
}

// newCollector returns a collector with the default configuration whose
// clock stands still at t0.
func newCollector(t *testing.T) *Collector {
	t.Helper()
	c, err := NewCollector(DefaultBackupConfig())
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	c.now = func() time.Time { return t0 }
	return c
}

// afterGrace is the first time at which a run that ended at t0 is reported.
var afterGrace = t0.Add(DefaultBackupConfig().EndGrace)

func addAll(t *testing.T, c *Collector, lines []string, result string) {
	t.Helper()
	for _, l := range lines {
		if _, err := c.Add(outputEntry(invID, l)); err != nil {
			t.Fatalf("Add(%q): %v", l, err)
		}
	}
	if _, err := c.Add(endEntry(invID, result, t0.Add(time.Minute))); err != nil {
		t.Fatalf("Add(end): %v", err)
	}
}

func readyOne(t *testing.T, c *Collector) Report {
	t.Helper()
	rs := c.Ready(afterGrace)
	if len(rs) != 1 {
		t.Fatalf("Ready returned %d reports, want 1", len(rs))
	}
	return rs[0]
}

func TestBackupSuccess(t *testing.T) {
	c := newCollector(t)
	addAll(t, c, backupFirstRun, ResultSuccess)

	want := Report{
		InvocationID: invID,
		Unit:         unit,
		Host:         "odyssey",
		Result:       ResultSuccess,
		HasOutput:    true,
		Summary: Summary{
			Snapshot:       "50dd7c39",
			Files:          Counts{New: 4},
			Dirs:           Counts{New: 8},
			Added:          "590.051 KiB",
			Stored:         "589.037 KiB",
			ProcessedFiles: 4,
			ProcessedSize:  "585.940 KiB",
			Duration:       "0:00",
		},
		Start: t0,
		End:   t0.Add(time.Minute),
	}
	if got := readyOne(t, c); !reflect.DeepEqual(got, want) {
		t.Errorf("report = %+v\nwant %+v", got, want)
	}
	if c.Len() != 0 {
		t.Errorf("Len = %d after Ready, want 0", c.Len())
	}
}

func TestBackupIncomplete(t *testing.T) {
	c := newCollector(t)
	addAll(t, c, backupUnreadable, "exit-code")

	r := readyOne(t, c)
	if r.Result != "exit-code" || r.Summary.Snapshot != "858000ab" || !r.Summary.Incomplete {
		t.Errorf("result=%q snapshot=%q incomplete=%v, want exit-code 858000ab true", r.Result, r.Summary.Snapshot, r.Summary.Incomplete)
	}
	if want := []string{"error: open /srv/data/secret: permission denied"}; !reflect.DeepEqual(r.Issues, want) {
		t.Errorf("issues = %q, want %q", r.Issues, want)
	}
}

func TestBackupFatal(t *testing.T) {
	c := newCollector(t)
	addAll(t, c, backupWrongPassword, "exit-code")

	r := readyOne(t, c)
	if r.Summary != (Summary{}) {
		t.Errorf("summary = %+v, want zero", r.Summary)
	}
	if !reflect.DeepEqual(r.Issues, backupWrongPassword) {
		t.Errorf("issues = %q, want %q", r.Issues, backupWrongPassword)
	}
}

func TestCheckOutput(t *testing.T) {
	tests := []struct {
		name  string
		lines []string
		want  []string
	}{
		{"ok", checkOK, nil},
		{"locked", checkLocked, checkLocked[2:]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector(t)
			addAll(t, c, tt.lines, ResultSuccess)
			if got := readyOne(t, c).Issues; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("issues = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEndWithoutOutput(t *testing.T) {
	c := newCollector(t)
	if _, err := c.Add(endEntry(invID, "exit-code", t0)); err != nil {
		t.Fatalf("Add: %v", err)
	}
	r := readyOne(t, c)
	if r.Result != "exit-code" || r.HasOutput || r.Host != "odyssey" || !r.End.Equal(t0) {
		t.Errorf("report = %+v, want exit-code without output", r)
	}
}

func TestRunHeldUntilEnd(t *testing.T) {
	c := newCollector(t)
	if _, err := c.Add(outputEntry(invID, "using parent snapshot 189a4eca")); err != nil {
		t.Fatalf("Add: %v", err)
	}

	// restic is silent while it backs up, so a day without output is normal.
	if rs := c.Ready(t0.Add(47 * time.Hour)); len(rs) != 0 {
		t.Fatalf("Ready after 47h = %d reports, want 0", len(rs))
	}
	if c.Len() != 1 {
		t.Errorf("Len = %d, want 1", c.Len())
	}
}

func TestOverdueRunReportedTwice(t *testing.T) {
	c := newCollector(t)
	if _, err := c.Add(outputEntry(invID, "using parent snapshot 189a4eca")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	overdue := t0.Add(48*time.Hour + time.Second)
	rs := c.Ready(overdue)
	if len(rs) != 1 || rs[0].Result != "" {
		t.Fatalf("Ready after MaxRunTime = %+v, want one unfinished report", rs)
	}
	if c.Len() != 1 {
		t.Errorf("Len = %d after the overdue report, want 1 so the cursor is held", c.Len())
	}
	if rs := c.Ready(overdue.Add(time.Hour)); len(rs) != 0 {
		t.Errorf("Ready again = %+v, want the overdue run reported once", rs)
	}

	// The summary and the end arrive after the overdue report and complete the
	// same run.
	c.now = func() time.Time { return overdue.Add(2 * time.Hour) }
	addAll(t, c, backupFirstRun[1:], ResultSuccess)
	rs = c.Ready(overdue.Add(3 * time.Hour))
	if len(rs) != 1 || rs[0].Result != ResultSuccess || rs[0].Summary.Snapshot != "50dd7c39" {
		t.Fatalf("Ready after the end = %+v, want the finished run", rs)
	}
}

func TestAbandonedRunReportedAtEnd(t *testing.T) {
	tests := []struct {
		name         string
		late         []string
		result       string
		wantSnapshot string
	}{
		{"summary and end", backupFirstRun[1:], ResultSuccess, "50dd7c39"},
		{"end without output", nil, "signal", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector(t)
			if _, err := c.Add(outputEntry(invID, "x")); err != nil {
				t.Fatalf("Add: %v", err)
			}
			if rs := c.Ready(t0.Add(49 * time.Hour)); len(rs) != 1 {
				t.Fatalf("Ready = %d reports, want the overdue report", len(rs))
			}
			if rs := c.Ready(t0.Add(97 * time.Hour)); len(rs) != 0 {
				t.Errorf("Ready = %+v, want the output dropped silently", rs)
			}
			if len(c.runs) != 0 {
				t.Errorf("%d runs buffered, want the abandoned run dropped", len(c.runs))
			}

			end := t0.Add(100 * time.Hour)
			c.now = func() time.Time { return end }
			for _, l := range tt.late {
				e := outputEntry(invID, l)
				e.Realtime = end
				if _, err := c.Add(e); err != nil {
					t.Fatalf("Add(%q): %v", l, err)
				}
			}
			if _, err := c.Add(endEntry(invID, tt.result, end)); err != nil {
				t.Fatalf("Add(end): %v", err)
			}
			rs := c.Ready(end.Add(time.Minute))
			if len(rs) != 1 {
				t.Fatalf("Ready after the end = %+v, want one report", rs)
			}
			if r := rs[0]; r.Result != tt.result || r.Summary.Snapshot != tt.wantSnapshot || !r.HasOutput || len(r.Issues) != 0 {
				t.Errorf("report = %+v, want result %q and snapshot %q", r, tt.result, tt.wantSnapshot)
			}
			if _, err := c.Add(outputEntry(invID, "late")); err != nil || c.Len() != 0 {
				t.Errorf("Add after report: %v, Len %d; want ignored", err, c.Len())
			}
		})
	}
}

func TestAbandonedRunOverdueReportedOnce(t *testing.T) {
	c := newCollector(t)
	if _, err := c.Add(outputEntry(invID, "x")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	c.Ready(t0.Add(49 * time.Hour))
	if rs := c.Ready(t0.Add(95 * time.Hour)); len(rs) != 0 || c.Len() != 1 {
		t.Errorf("Ready = %+v, Len %d before twice MaxRunTime; want the run still held", rs, c.Len())
	}
	if rs := c.Ready(t0.Add(97 * time.Hour)); len(rs) != 0 || c.Len() != 0 {
		t.Errorf("Ready = %+v, Len %d after twice MaxRunTime; want the run dropped so the cursor moves on", rs, c.Len())
	}

	at := t0.Add(100 * time.Hour)
	c.now = func() time.Time { return at }
	e := outputEntry(invID, "error: open /srv/x: permission denied")
	e.Realtime = at
	if _, err := c.Add(e); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if c.Len() != 1 {
		t.Errorf("Len = %d, want the resumed run to hold the cursor", c.Len())
	}
	if rs := c.Ready(at.Add(49 * time.Hour)); len(rs) != 0 {
		t.Errorf("Ready = %+v, want no second overdue report", rs)
	}
}

func TestEndWaitsForLateOutput(t *testing.T) {
	c := newCollector(t)
	if _, err := c.Add(outputEntry(invID, "using parent snapshot 189a4eca")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := c.Add(endEntry(invID, ResultSuccess, t0)); err != nil {
		t.Fatalf("Add(end): %v", err)
	}
	if rs := c.Ready(afterGrace.Add(-time.Nanosecond)); len(rs) != 0 {
		t.Fatalf("Ready within the grace = %+v, want none", rs)
	}
	if _, err := c.Add(outputEntry(invID, "snapshot 50dd7c39 saved")); err != nil {
		t.Fatalf("Add(late): %v", err)
	}
	if r := readyOne(t, c); r.Summary.Snapshot != "50dd7c39" {
		t.Errorf("snapshot = %q, want the line stored after the end", r.Summary.Snapshot)
	}
}

func TestOutputAfterReportIgnored(t *testing.T) {
	c := newCollector(t)
	addAll(t, c, backupWrongPassword, "exit-code")
	readyOne(t, c)

	ok, err := c.Add(outputEntry(invID, "late"))
	if ok || err != nil || c.Len() != 0 {
		t.Errorf("Add after report = %v, %v, Len %d; want ignored", ok, err, c.Len())
	}
}

func TestExtendIdle(t *testing.T) {
	c := newCollector(t)
	if _, err := c.Add(outputEntry(invID, "x")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	c.ExtendIdle(time.Hour)
	if rs := c.Ready(t0.Add(48*time.Hour + time.Minute)); len(rs) != 0 {
		t.Errorf("Ready = %d reports after ExtendIdle, want 0", len(rs))
	}
}

func TestIssuesCapped(t *testing.T) {
	cfg := DefaultBackupConfig()
	cfg.MaxIssues = 2
	c, err := NewCollector(cfg)
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	c.now = func() time.Time { return t0 }
	var lines []string
	for i := range 10 {
		lines = append(lines, fmt.Sprintf("error: open /f%d: permission denied", i))
	}
	addAll(t, c, append(lines, backupFirstRun...), ResultSuccess)

	r := readyOne(t, c)
	if len(r.Issues) != 2 || len(r.TailIssues) != maxTailIssues || r.OmittedIssues != 3 {
		t.Errorf("issues = %d, tail = %d, omitted = %d, want 2, %d and 3", len(r.Issues), len(r.TailIssues), r.OmittedIssues, maxTailIssues)
	}
	if want := "error: open /f9: permission denied"; r.TailIssues[maxTailIssues-1] != want {
		t.Errorf("last tail line = %q, want %q", r.TailIssues[maxTailIssues-1], want)
	}
	if r.Summary.Snapshot != "50dd7c39" {
		t.Errorf("snapshot = %q, want the summary kept after the cap", r.Summary.Snapshot)
	}
}

func TestIgnoredEntries(t *testing.T) {
	other := outputEntry(invID, "x")
	other.Fields["_SYSTEMD_UNIT"] = "sshd.service"
	pre := outputEntry(invID, "Failed to stop forgejo.service: Unit forgejo.service not loaded.")
	pre.Fields["_COMM"] = "systemctl"
	noMsg := outputEntry(invID, "")
	delete(noMsg.Fields, "MESSAGE")
	otherEnd := endEntry(invID, ResultSuccess, t0)
	otherEnd.Fields["UNIT"] = "sshd.service"
	start := endEntry(invID, ResultSuccess, t0)
	start.Fields["MESSAGE_ID"] = "39f53479d3a045ac8e11786248231fbf"

	c := newCollector(t)
	for _, e := range []journal.Entry{other, pre, noMsg, otherEnd, start} {
		ok, err := c.Add(e)
		if ok || err != nil {
			t.Errorf("Add(%v) = %v, %v, want false, nil", e.Fields, ok, err)
		}
	}
	if c.Len() != 0 {
		t.Errorf("Len = %d, want 0", c.Len())
	}
}

func TestUntrustedEntries(t *testing.T) {
	tests := []struct {
		name   string
		entry  journal.Entry
		mutate func(map[string]string)
	}{
		{"non-root output", outputEntry(invID, "x"), func(f map[string]string) { f["_UID"] = "1000" }},
		{"syslog output", outputEntry(invID, "x"), func(f map[string]string) { f["_TRANSPORT"] = "syslog" }},
		{"bad invocation", outputEntry(invID, "x"), func(f map[string]string) { f["_SYSTEMD_INVOCATION_ID"] = "x" }},
		{"end not from PID 1", endEntry(invID, ResultSuccess, t0), func(f map[string]string) { f["_PID"] = "42" }},
		{"end with bad result", endEntry(invID, "exit-code", t0), func(f map[string]string) { f["UNIT_RESULT"] = "<b>" }},
		{"end with bad invocation", endEntry(invID, ResultSuccess, t0), func(f map[string]string) { f["INVOCATION_ID"] = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.mutate(tt.entry.Fields)
			c := newCollector(t)
			if _, err := c.Add(tt.entry); !errors.Is(err, ErrUntrustedSource) {
				t.Errorf("Add = %v, want ErrUntrustedSource", err)
			}
			if c.Len() != 0 {
				t.Errorf("Len = %d, want 0", c.Len())
			}
		})
	}
}

func TestInvocationReusedAcrossUnits(t *testing.T) {
	cfg := DefaultBackupConfig()
	cfg.Units = append(cfg.Units, "restic-check.service")
	c, err := NewCollector(cfg)
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	if _, err := c.Add(outputEntry(invID, "x")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	e := outputEntry(invID, "y")
	e.Fields["_SYSTEMD_UNIT"] = "restic-check.service"
	if _, err := c.Add(e); !errors.Is(err, ErrUntrustedSource) {
		t.Errorf("Add = %v, want ErrUntrustedSource", err)
	}
}

func TestTooManyInvocations(t *testing.T) {
	c := newCollector(t)
	for i := range maxInvocations {
		if _, err := c.Add(outputEntry(fmt.Sprintf("%032x", i), "x")); err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
	}
	if _, err := c.Add(outputEntry(fmt.Sprintf("%032x", maxInvocations), "x")); !errors.Is(err, ErrTooManyInvocations) {
		t.Errorf("Add = %v, want ErrTooManyInvocations", err)
	}
}

func TestBacklogBeyondCapReported(t *testing.T) {
	const runs = maxInvocations + 4
	c := newCollector(t)
	var got []string
	for i := range runs {
		id, at := fmt.Sprintf("%032x", i+1), t0.Add(time.Duration(i)*time.Hour)
		out := outputEntry(id, "snapshot 50dd7c39 saved")
		out.Realtime = at
		for _, e := range []journal.Entry{out, endEntry(id, ResultSuccess, at.Add(time.Minute))} {
			if _, err := c.Add(e); err != nil {
				t.Fatalf("Add(run %d): %v", i, err)
			}
			for _, r := range c.Ready(t0) {
				got = append(got, r.InvocationID)
			}
		}
	}
	for _, r := range c.Ready(afterGrace) {
		got = append(got, r.InvocationID)
	}
	if len(got) != runs {
		t.Fatalf("%d runs reported, want %d", len(got), runs)
	}
	for i, id := range got {
		if want := fmt.Sprintf("%032x", i+1); id != want {
			t.Errorf("report %d = %s, want %s", i, id, want)
		}
	}
}

func TestEnding(t *testing.T) {
	c := newCollector(t)
	if _, err := c.Add(outputEntry(invID, "x")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if c.Ending(unit) {
		t.Error("Ending = true for a run in progress")
	}
	if _, err := c.Add(endEntry(invID, ResultSuccess, t0)); err != nil {
		t.Fatalf("Add(end): %v", err)
	}
	if !c.Ending(unit) || c.Ending("other.service") {
		t.Error("Ending does not report just the unit whose run ended")
	}
	readyOne(t, c)
	if c.Ending(unit) {
		t.Error("Ending = true after the report")
	}
}

func TestSanitizedIssue(t *testing.T) {
	c := newCollector(t)
	addAll(t, c, []string{"error: open /srv/\x1b[31mx: permission denied"}, "exit-code")
	if got, want := readyOne(t, c).Issues, []string{"error: open /srv/\uFFFD[31mx: permission denied"}; !reflect.DeepEqual(got, want) {
		t.Errorf("issues = %q, want %q", got, want)
	}
}

func TestNewCollectorRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"no units", func(c *Config) { c.Units = nil }},
		{"empty unit", func(c *Config) { c.Units = []string{""} }},
		{"no comms", func(c *Config) { c.Comms = nil }},
		{"zero run time", func(c *Config) { c.MaxRunTime = 0 }},
		{"negative grace", func(c *Config) { c.EndGrace = -time.Second }},
		{"zero issues", func(c *Config) { c.MaxIssues = 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultBackupConfig()
			tt.mutate(&cfg)
			if _, err := NewCollector(cfg); err == nil {
				t.Error("NewCollector succeeded, want error")
			}
		})
	}
}

func TestSummaryLookalikesAreIssues(t *testing.T) {
	lines := []string{
		"snapshot 50DD7C39 saved",
		"Files: many new, 0 changed, 0 unmodified",
		"Added to the repository: 1 KiB (`@everyone` stored)",
		"processed 4 files, 585.940 KiB in soon",
	}
	c := newCollector(t)
	addAll(t, c, lines, ResultSuccess)
	r := readyOne(t, c)
	if r.Summary != (Summary{}) {
		t.Errorf("summary = %+v, want zero", r.Summary)
	}
	if !reflect.DeepEqual(r.Issues, lines) {
		t.Errorf("issues = %q, want %q", r.Issues, lines)
	}
}

func TestAddedSmallSizesPadded(t *testing.T) {
	var s Summary
	if !s.parseLine("Added to the repository: 0 B   (0 B   stored)") {
		t.Fatal("padded Added line not parsed")
	}
	if s.Added != "0 B" || s.Stored != "0 B" {
		t.Errorf("Added, Stored = %q, %q; want 0 B, 0 B", s.Added, s.Stored)
	}
}

func TestFatalDiscardsEarlierSnapshot(t *testing.T) {
	// The file name "x\nsnapshot deadbeef saved\ny" in an error message
	// yields a snapshot line that restic did not write as its report.
	lines := []string{
		"error: lstat /home/mallory/x",
		"snapshot deadbeef saved",
		"y: permission denied",
		"Fatal: unable to save snapshot: no space left on device",
	}
	c := newCollector(t)
	addAll(t, c, lines, "exit-code")
	if r := readyOne(t, c); r.Summary.Snapshot != "" {
		t.Errorf("Snapshot = %q, want none after a fatal error", r.Summary.Snapshot)
	}
}

func TestRunInterruptedByReboot(t *testing.T) {
	c := newCollector(t)
	e := outputEntry(invID, "using parent snapshot 189a4eca")
	e.Fields["_BOOT_ID"] = "1111"
	if _, err := c.Add(e); err != nil {
		t.Fatalf("Add: %v", err)
	}
	same := outputEntry("fedcba9876543210fedcba9876543210", "x")
	same.Fields["_SYSTEMD_UNIT"] = "other.service"
	same.Fields["_BOOT_ID"] = "1111"
	same.Realtime = t0.Add(time.Minute)
	if _, err := c.Add(same); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if c.Len() != 1 {
		t.Fatalf("Len = %d after an entry of the same boot, want 1", c.Len())
	}

	next := endEntry("fedcba9876543210fedcba9876543210", ResultSuccess, t0.Add(time.Hour))
	next.Fields["UNIT"] = "other.service"
	next.Fields["_BOOT_ID"] = "2222"
	if _, err := c.Add(next); err != nil {
		t.Fatalf("Add: %v", err)
	}
	r := readyOne(t, c)
	if !r.Interrupted || r.Result != "" {
		t.Errorf("report = %+v, want an interrupted run", r)
	}
	if c.Len() != 0 {
		t.Errorf("Len = %d, want the interrupted run released", c.Len())
	}
}

func TestOverdueByJournalTime(t *testing.T) {
	// After a restart, the agent reads a run that began 49h earlier in
	// journal time. It is overdue although the collector just received it.
	c := newCollector(t)
	if _, err := c.Add(outputEntry(invID, "using parent snapshot 189a4eca")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	later := outputEntry("fedcba9876543210fedcba9876543210", "x")
	later.Fields["_SYSTEMD_UNIT"] = "other.service"
	later.Realtime = t0.Add(49 * time.Hour)
	if _, err := c.Add(later); err != nil {
		t.Fatalf("Add: %v", err)
	}

	if rs := c.Ready(t0); len(rs) != 1 || rs[0].Result != "" {
		t.Errorf("Ready = %+v, want one unfinished report", rs)
	}
	if c.Len() != 1 {
		t.Errorf("Len = %d, want the overdue run to keep holding the cursor", c.Len())
	}
}

func TestLongMaxRunTimeDoesNotOverflow(t *testing.T) {
	cfg := DefaultBackupConfig()
	cfg.MaxRunTime = 1_500_000 * time.Hour
	c, err := NewCollector(cfg)
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	c.now = func() time.Time { return t0 }
	if _, err := c.Add(outputEntry(invID, "x")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	c.Ready(t0.Add(time.Second))
	if c.Len() != 1 {
		t.Errorf("Len = %d, want the run kept", c.Len())
	}
}

func outputEntryPID(pid, msg string) journal.Entry {
	e := outputEntry(invID, msg)
	e.Fields["_PID"] = pid
	return e
}

func TestForgedSnapshotWithoutFatalDiscarded(t *testing.T) {
	// restic exits without a "Fatal: " line when it is canceled or hits a
	// generic error, so the quoted snapshot line is followed by other text.
	c := newCollector(t)
	for _, l := range []string{"error: lstat /home/mallory/x", "snapshot deadbeef saved", "y: context canceled"} {
		if _, err := c.Add(outputEntryPID("100", l)); err != nil {
			t.Fatalf("Add(%q): %v", l, err)
		}
	}
	if _, err := c.Add(endEntry(invID, "exit-code", t0)); err != nil {
		t.Fatalf("Add(end): %v", err)
	}
	if r := readyOne(t, c); r.Summary.Snapshot != "" {
		t.Errorf("Snapshot = %q, want none", r.Summary.Snapshot)
	}
}

func TestSnapshotKeptAgainstOtherProcess(t *testing.T) {
	c := newCollector(t)
	steps := []struct{ pid, line string }{
		{"100", "snapshot 50dd7c39 saved"},
		{"100", incompleteLine},
		{"100", ""},
		{"200", "Fatal: unable to open repository"},
	}
	for _, st := range steps {
		if _, err := c.Add(outputEntryPID(st.pid, st.line)); err != nil {
			t.Fatalf("Add(%q): %v", st.line, err)
		}
	}
	if _, err := c.Add(endEntry(invID, "exit-code", t0)); err != nil {
		t.Fatalf("Add(end): %v", err)
	}
	r := readyOne(t, c)
	if r.Summary.Snapshot != "50dd7c39" || !r.Summary.Incomplete {
		t.Errorf("summary = %+v, want the snapshot kept", r.Summary)
	}
}

func TestIssuesKeepFinalFatal(t *testing.T) {
	var lines []string
	for i := range 25 {
		lines = append(lines, fmt.Sprintf("error: open /f%d: permission denied", i))
	}
	fatal := "Fatal: unable to save snapshot: no space left on device"
	c := newCollector(t)
	addAll(t, c, append(lines, fatal), "exit-code")
	r := readyOne(t, c)
	if got := r.TailIssues[len(r.TailIssues)-1]; got != fatal {
		t.Errorf("last tail line = %q, want %q", got, fatal)
	}
	if want := 26 - c.cfg.MaxIssues - maxTailIssues; r.OmittedIssues != want {
		t.Errorf("omitted = %d, want %d", r.OmittedIssues, want)
	}
}

func TestOverdueRunHeldOnOutput(t *testing.T) {
	c := newCollector(t)
	if _, err := c.Add(outputEntry(invID, "using parent snapshot 189a4eca")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	overdue := t0.Add(48*time.Hour + time.Second)
	if rs := c.Ready(overdue); len(rs) != 1 {
		t.Fatalf("Ready = %d reports, want the overdue report", len(rs))
	}
	if _, err := c.Add(outputEntry(invID, "snapshot 50dd7c39 saved")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if c.Len() != 1 {
		t.Errorf("Len = %d after new output, want 1", c.Len())
	}
	if rs := c.Ready(overdue.Add(time.Hour)); len(rs) != 0 {
		t.Errorf("Ready = %+v, want no second overdue report", rs)
	}
}

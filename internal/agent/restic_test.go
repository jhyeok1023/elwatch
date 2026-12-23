package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/restic"
	"github.com/jhyeok1023/elwatch/internal/state"
)

const (
	backupUnit = "restic-backup.service"
	checkUnit  = "restic-check.service"
	staleAfter = 26 * time.Hour
)

// resticBackupOutput is restic 0.20.0 backup output written to a pipe.
var resticBackupOutput = []string{
	"using parent snapshot 50dd7c39",
	"",
	"Files:           0 new,     0 changed,     4 unmodified",
	"Dirs:            0 new,     1 changed,     7 unmodified",
	"Added to the repository: 347 B (287 B stored)",
	"",
	"processed 4 files, 585.940 KiB in 0:00",
	"snapshot 127a8d8b saved",
}

type fakeBackups struct {
	mu      sync.Mutex
	records map[string]state.Backup
	loadErr error
	saves   int
}

func (s *fakeBackups) LoadBackups([]string) (map[string]state.Backup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.records), s.loadErr
}

func (s *fakeBackups) SaveBackups(records map[string]state.Backup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = maps.Clone(records)
	s.saves++
	return nil
}

// Get returns the record of backupUnit.
func (s *fakeBackups) Get() state.Backup { return s.GetUnit(backupUnit) }

func (s *fakeBackups) GetUnit(unit string) state.Backup {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.records[unit]
}

func resticOutput(cursor, unit, msg string, at time.Time) journal.Entry {
	return journal.Entry{
		Cursor:   cursor,
		Realtime: at,
		Fields: map[string]string{
			"MESSAGE":                msg,
			"_UID":                   "0",
			"_SYSTEMD_UNIT":          unit,
			"_COMM":                  "restic",
			"_TRANSPORT":             "stdout",
			"_SYSTEMD_INVOCATION_ID": invID,
			"_HOSTNAME":              "odyssey",
		},
	}
}

func resticEnd(cursor, unit, result string, at time.Time) journal.Entry {
	e := failureEntry(cursor, unit, at)
	if result == restic.ResultSuccess {
		e = dnfFinished(cursor)
		e.Realtime = at
		e.Fields["UNIT"] = unit
		e.Fields["MESSAGE"] = unit + ": Deactivated successfully."
	} else {
		e.Fields["UNIT_RESULT"] = result
	}
	return e
}

func resticRun(prefix, unit string, lines []string, result string, at time.Time) []journal.Entry {
	var es []journal.Entry
	for i, l := range lines {
		es = append(es, resticOutput(fmt.Sprintf("%s%d", prefix, i), unit, l, at))
	}
	return append(es, resticEnd(prefix+"end", unit, result, at.Add(time.Minute)))
}

// resticMessages returns the restic alerts, leaving out the unit failure
// alerts that UnitFailureAlert sends for the same failed runs.
func (h *resticHarness) resticMessages() []notify.Message {
	var out []notify.Message
	for _, m := range h.notifier.Messages() {
		if strings.HasPrefix(m.Title, "restic") {
			out = append(out, m)
		}
	}
	return out
}

type resticHarness struct {
	*harness
	backups *fakeBackups
}

func newResticHarness(t *testing.T, entries []journal.Entry, initial state.Backup, opts ...Option) *resticHarness {
	t.Helper()
	return newResticUnitsHarness(t, entries, map[string]state.Backup{backupUnit: initial}, opts...)
}

// newResticUnitsHarness watches each unit of initial for backups.
func newResticUnitsHarness(t *testing.T, entries []journal.Entry, initial map[string]state.Backup, opts ...Option) *resticHarness {
	t.Helper()
	// Without an end grace, finished runs are reported on the entry that ends
	// them instead of on a later tick.
	backupCfg := restic.DefaultBackupConfig()
	backupCfg.EndGrace = 0
	backupCfg.Units = slices.Sorted(maps.Keys(initial))
	backups, err := restic.NewCollector(backupCfg)
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	checkCfg := restic.DefaultCheckConfig()
	checkCfg.Units = []string{checkUnit}
	checkCfg.EndGrace = 0
	checks, err := restic.NewCollector(checkCfg)
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	store := &fakeBackups{records: initial}
	opts = append([]Option{WithResticBackup(backups, store, staleAfter), WithResticCheck(checks)}, opts...)
	return &resticHarness{harness: newHarness(t, entries, opts...), backups: store}
}

func TestResticBackupNotified(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	entries := resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, at)
	h := newResticHarness(t, entries, state.Backup{Since: at.Add(-24 * time.Hour)})
	h.run(t, func() bool { return len(h.resticMessages()) == 1 && len(h.store.Saved()) > 0 })

	want := notify.Message{
		Title:    "restic 백업 완료",
		Severity: notify.SeverityInfo,
		Fields: []notify.Field{
			{Name: "호스트", Value: "odyssey", Short: true},
			{Name: "유닛", Value: backupUnit, Short: true, Literal: true},
			{Name: "결과", Value: "success", Short: true, Literal: true},
			{Name: "스냅샷", Value: "127a8d8b", Short: true, Literal: true},
			{Name: "파일", Value: "신규 0 · 변경 0 · 유지 4", Short: true},
			{Name: "디렉터리", Value: "신규 0 · 변경 1 · 유지 7", Short: true},
			{Name: "추가", Value: "347 B (저장 287 B)", Short: true},
			{Name: "처리", Value: "파일 4개, 585.940 KiB", Short: true},
			{Name: "소요 시간", Value: "0:00", Short: true, Literal: true},
		},
		Time: at.Add(time.Minute),
	}
	if msgs := h.notifier.Messages(); !reflect.DeepEqual(msgs, []notify.Message{want}) {
		t.Errorf("messages = %+v\nwant [%+v]", msgs, want)
	}
	wantBackup := state.Backup{Since: at.Add(time.Minute), Snapshot: "127a8d8b", Host: "odyssey"}
	if got := h.backups.Get(); got != wantBackup {
		t.Errorf("backup = %+v, want %+v", got, wantBackup)
	}
	if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"bend"}) {
		t.Errorf("saved = %v, want only the cursor after the run ended", got)
	}
}

func TestResticBackupHeldUntilEnd(t *testing.T) {
	at := time.Now()
	entries := []journal.Entry{
		resticOutput("b0", backupUnit, "using parent snapshot 50dd7c39", at),
		sshEntry("s0", "Accepted publickey for alice from 192.0.2.1 port 50000 ssh2: ED25519 SHA256:abc"),
	}
	h := newResticHarness(t, entries, state.Backup{Since: at})
	h.run(t, func() bool { return len(h.notifier.Messages()) == 1 })

	if got := h.store.Saved(); len(got) != 0 {
		t.Errorf("saved = %v while a backup runs, want none", got)
	}
}

func TestResticBackupProblems(t *testing.T) {
	tests := []struct {
		name      string
		lines     []string
		result    string
		wantTitle string
		wantSev   notify.Severity
		wantBody  string
		recorded  bool
	}{
		{
			name:      "fatal",
			lines:     []string{"Fatal: wrong password or no key found"},
			result:    "exit-code",
			wantTitle: "restic 백업 실패",
			wantSev:   notify.SeverityCritical,
			wantBody:  "Fatal: wrong password or no key found",
		},
		{
			name:      "success without snapshot",
			lines:     []string{"something new"},
			result:    restic.ResultSuccess,
			wantTitle: "restic 백업: 스냅샷 확인 안 됨",
			wantSev:   notify.SeverityWarning,
			wantBody:  "something new",
		},
		{
			name:      "unreadable files",
			lines:     append([]string{"error: open /srv/x: permission denied"}, append(resticBackupOutput, "Warning: at least one source file could not be read")...),
			result:    "exit-code",
			wantTitle: "restic 백업: 일부 파일 읽기 실패",
			wantSev:   notify.SeverityWarning,
			wantBody:  "error: open /srv/x: permission denied",
			recorded:  true,
		},
		{
			name:      "post command failed",
			lines:     resticBackupOutput,
			result:    "exit-code",
			wantTitle: "restic 백업: 스냅샷 저장, 유닛은 실패",
			wantSev:   notify.SeverityWarning,
			recorded:  true,
		},
		{
			name:      "credentials removed",
			lines:     []string{"Fatal: unable to open repository at rest:https://user:hunter2@backup.example/repo"},
			result:    "exit-code",
			wantTitle: "restic 백업 실패",
			wantSev:   notify.SeverityCritical,
			wantBody:  "Fatal: unable to open repository at rest:https://***@backup.example/***",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at := time.Now()
			start := state.Backup{Since: at.Add(-time.Hour)}
			h := newResticHarness(t, resticRun("b", backupUnit, tt.lines, tt.result, at), start)
			h.run(t, func() bool { return len(h.resticMessages()) == 1 })

			m := h.resticMessages()[0]
			if m.Title != tt.wantTitle || m.Severity != tt.wantSev || m.Body != tt.wantBody {
				t.Errorf("message = %q %v %q, want %q %v %q", m.Title, m.Severity, m.Body, tt.wantTitle, tt.wantSev, tt.wantBody)
			}
			if got := fieldMap(m)["결과"]; got != tt.result {
				t.Errorf("result field = %q, want %q", got, tt.result)
			}
			if recorded := h.backups.Get() != start; recorded != tt.recorded {
				t.Errorf("backup recorded = %v, want %v", recorded, tt.recorded)
			}
		})
	}
}

func TestResticCheck(t *testing.T) {
	locked := []string{
		"create exclusive lock for repository",
		"unable to create lock in backend: repository is already locked by PID 6568 on vm by root (UID 0, GID 0)",
	}
	at := time.Now()
	bad := resticRun("bad", checkUnit, locked, "exit-code", at.Add(time.Hour))
	for _, e := range bad {
		for _, f := range []string{"_SYSTEMD_INVOCATION_ID", "INVOCATION_ID"} {
			if _, ok := e.Fields[f]; ok {
				e.Fields[f] = "fedcba9876543210fedcba9876543210"
			}
		}
	}
	entries := append(resticRun("ok", checkUnit, []string{"load indexes", "no errors were found"}, restic.ResultSuccess, at), bad...)
	h := newResticHarness(t, entries, state.Backup{Since: at})
	h.run(t, func() bool { return len(h.store.Saved()) > 0 && h.store.Saved()[len(h.store.Saved())-1] == "badend" })

	msgs := h.resticMessages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %+v, want only the failed check", msgs)
	}
	if m := msgs[0]; m.Title != "restic check 실패" || m.Severity != notify.SeverityCritical || m.Body != locked[1] || !m.Preformatted {
		t.Errorf("message = %+v", m)
	}
	if !strings.Contains(h.logs.String(), "restic check passed") {
		t.Errorf("logs lack the passed check:\n%s", h.logs.String())
	}
}

func TestResticStaleNotifiedOnce(t *testing.T) {
	since := time.Now().Add(-27 * time.Hour)
	initial := state.Backup{Since: since, Snapshot: "50dd7c39", Host: "odyssey"}
	h := newResticHarness(t, nil, initial, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return h.backups.Get().Stale })

	// Let a few more ticks pass to show that the alert is not repeated.
	time.Sleep(20 * time.Millisecond)
	msgs := h.notifier.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %+v, want one", msgs)
	}
	want := map[string]string{"호스트": "odyssey", "유닛": backupUnit, "마지막 스냅샷": "50dd7c39", "경과": "27시간", "기준": "26시간"}
	if m := msgs[0]; m.Title != "restic 백업 누락" || m.Severity != notify.SeverityCritical || !reflect.DeepEqual(fieldMap(m), want) {
		t.Errorf("message = %+v, want fields %v", m, want)
	}
}

func TestResticStalePerUnit(t *testing.T) {
	const otherUnit = "restic-db.service"
	now := time.Now()
	old := state.Backup{Since: now.Add(-27 * time.Hour), Snapshot: "50dd7c39", Host: "odyssey"}
	entries := resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, now.Add(-time.Hour))
	h := newResticUnitsHarness(t, entries, map[string]state.Backup{backupUnit: old, otherUnit: old},
		WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return h.backups.GetUnit(otherUnit).Stale })

	var missing []string
	for _, m := range h.resticMessages() {
		if m.Title == "restic 백업 누락" {
			missing = append(missing, fieldMap(m)["유닛"])
		}
	}
	if want := []string{otherUnit}; !slices.Equal(missing, want) {
		t.Errorf("missing backups notified for %q, want %q", missing, want)
	}
	if b := h.backups.Get(); b.Stale || b.Snapshot != "127a8d8b" {
		t.Errorf("backup of %s = %+v, want the new snapshot", backupUnit, b)
	}
}

func TestResticNewUnitMeasuredFromNow(t *testing.T) {
	const newUnit = "restic-db.service"
	before := time.Now()
	recorded := state.Backup{Since: before.Add(-time.Hour), Snapshot: "50dd7c39"}
	h := newResticUnitsHarness(t, nil, map[string]state.Backup{backupUnit: recorded, newUnit: {}},
		WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return !h.backups.GetUnit(newUnit).Since.IsZero() })

	if b := h.backups.GetUnit(newUnit); b.Since.Before(before) || b.Snapshot != "" {
		t.Errorf("backup of the new unit = %+v, want watch start at about now", b)
	}
	if b := h.backups.Get(); b != recorded {
		t.Errorf("backup = %+v, want %+v kept", b, recorded)
	}
}

func TestResticStaleNotYetDue(t *testing.T) {
	initial := state.Backup{Since: time.Now().Add(-25 * time.Hour), Snapshot: "50dd7c39"}
	h := newResticHarness(t, nil, initial, WithTickInterval(time.Millisecond))
	h.run(t, func() bool {
		time.Sleep(20 * time.Millisecond)
		return true
	})
	if msgs := h.notifier.Messages(); len(msgs) != 0 {
		t.Errorf("messages = %+v, want none", msgs)
	}
}

func TestResticRecoveryAfterStale(t *testing.T) {
	since := time.Now().Add(-30 * time.Hour)
	initial := state.Backup{Since: since, Snapshot: "50dd7c39", Stale: true}
	at := time.Now().Add(-time.Hour)
	h := newResticHarness(t, resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, at), initial,
		WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return len(h.resticMessages()) == 1 })

	if m := h.resticMessages()[0]; m.Title != "restic 백업 완료 (누락 해소)" {
		t.Errorf("title = %q, want recovery", m.Title)
	}
	if b := h.backups.Get(); b.Stale || b.Snapshot != "127a8d8b" {
		t.Errorf("backup = %+v, want fresh record", b)
	}
}

// A run that was recorded before a restart is read again when the journal
// cursor was not saved. It must neither report the missing backup as resolved
// nor clear it, or the missing backup is notified again on the next tick.
func TestResticReplayedRunKeepsStale(t *testing.T) {
	at := time.Now().Add(-30 * time.Hour)
	initial := state.Backup{Since: at.Add(time.Minute), Snapshot: "127a8d8b", Host: "odyssey", Stale: true}
	h := newResticHarness(t, resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, at), initial,
		WithTickInterval(time.Millisecond))
	h.run(t, func() bool {
		if len(h.resticMessages()) == 0 {
			return false
		}
		// Let a few ticks pass to show that no missing backup alert follows.
		time.Sleep(20 * time.Millisecond)
		return true
	})

	msgs := h.resticMessages()
	if len(msgs) != 1 || msgs[0].Title != "restic 백업 완료" {
		var titles []string
		for _, m := range msgs {
			titles = append(titles, m.Title)
		}
		t.Errorf("titles = %q, want only the plain completion", titles)
	}
	if got := h.backups.Get(); got != initial {
		t.Errorf("backup = %+v, want %+v unchanged", got, initial)
	}
}

func TestResticOldBackupDoesNotRewind(t *testing.T) {
	now := time.Now()
	initial := state.Backup{Since: now.Add(-time.Hour), Snapshot: "aaaaaaaa"}
	h := newResticHarness(t, resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, now.Add(-48*time.Hour)), initial)
	h.run(t, func() bool { return len(h.resticMessages()) == 1 })

	if got := h.backups.Get(); got != initial {
		t.Errorf("backup = %+v, want unchanged %+v", got, initial)
	}
}

func TestResticNoRecordStartsNow(t *testing.T) {
	before := time.Now()
	h := newResticHarness(t, nil, state.Backup{}, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return !h.backups.Get().Since.IsZero() })

	if b := h.backups.Get(); b.Since.Before(before) || b.Snapshot != "" || b.Stale {
		t.Errorf("backup = %+v, want watch start at about now", b)
	}
	if msgs := h.notifier.Messages(); len(msgs) != 0 {
		t.Errorf("messages = %+v, want none", msgs)
	}
}

func TestResticFutureRecordReset(t *testing.T) {
	initial := state.Backup{Since: time.Now().Add(48 * time.Hour), Snapshot: "50dd7c39"}
	h := newResticHarness(t, nil, initial, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return h.backups.Get() != initial })

	if b := h.backups.Get(); b.Since.After(time.Now()) || b.Snapshot != "50dd7c39" {
		t.Errorf("backup = %+v, want measured from now with the snapshot kept", b)
	}
}

func TestResticRunWithoutOutputNotNotified(t *testing.T) {
	// The agent started while a backup ran, or ExecStartPre failed: only the
	// end is in the journal. UnitFailureAlert reports a failed unit.
	for _, result := range []string{restic.ResultSuccess, "exit-code"} {
		t.Run(result, func(t *testing.T) {
			e := resticEnd("e", backupUnit, result, time.Now())
			h := newResticHarness(t, []journal.Entry{e}, state.Backup{Since: time.Now()}, WithTickInterval(time.Millisecond))
			h.run(t, func() bool { return len(h.store.Saved()) == 1 })

			if msgs := h.resticMessages(); len(msgs) != 0 {
				t.Errorf("messages = %+v, want none", msgs)
			}
			if !strings.Contains(h.logs.String(), "restic run without output") {
				t.Errorf("logs lack the silent run:\n%s", h.logs.String())
			}
		})
	}
}

func TestResticOlderSnapshotReplacesWatchStart(t *testing.T) {
	now := time.Now()
	initial := state.Backup{Since: now.Add(-time.Hour), Stale: true}
	at := now.Add(-48 * time.Hour)
	h := newResticHarness(t, resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, at), initial)
	h.run(t, func() bool { return len(h.resticMessages()) == 1 })

	want := state.Backup{Since: at.Add(time.Minute), Snapshot: "127a8d8b", Host: "odyssey", Stale: true}
	if got := h.backups.Get(); got != want {
		t.Errorf("backup = %+v, want %+v", got, want)
	}
	if m := h.resticMessages()[0]; m.Title != "restic 백업 완료" {
		t.Errorf("title = %q, want no recovery for an older backup", m.Title)
	}
}

func overdueMessages(h *resticHarness) []notify.Message {
	var out []notify.Message
	for _, m := range h.resticMessages() {
		if m.Title == "restic 백업: 아직 끝나지 않음" {
			out = append(out, m)
		}
	}
	return out
}

// TestResticOverdueBackup checks that a run reported as unfinished still holds
// the cursor: if the agent restarted from a later one, it would never see the
// run's output again and could not report its result.
func TestResticOverdueBackup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entries := []journal.Entry{resticOutput("b0", backupUnit, "using parent snapshot 50dd7c39", time.Now())}
		h := newResticHarness(t, entries, state.Backup{Since: time.Now()})
		stop := h.start(t)
		defer stop()

		time.Sleep(49 * time.Hour)
		synctest.Wait()
		overdue := overdueMessages(h)
		if len(overdue) != 1 {
			t.Fatalf("overdue messages = %d, want 1", len(overdue))
		}
		if m := overdue[0]; m.Severity != notify.SeverityWarning || fieldMap(m)["결과"] != "진행 중" {
			t.Errorf("message = %+v", m)
		}
		if got := h.store.Saved(); len(got) != 0 {
			t.Errorf("saved = %v after the overdue report, want the cursor held", got)
		}
	})
}

func TestResticOverdueBackupDroppedReleasesCursor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entries := []journal.Entry{resticOutput("b0", backupUnit, "using parent snapshot 50dd7c39", time.Now())}
		h := newResticHarness(t, entries, state.Backup{Since: time.Now()})
		stop := h.start(t)
		defer stop()

		time.Sleep(95 * time.Hour)
		synctest.Wait()
		if got := h.store.Saved(); len(got) != 0 {
			t.Errorf("saved = %v before twice maxRunTime, want none", got)
		}

		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"b0"}) {
			t.Errorf("saved = %v after the run was dropped, want [b0]", got)
		}
		if n := len(overdueMessages(h)); n != 1 {
			t.Errorf("overdue messages = %d, want 1", n)
		}
	})
}

func TestResticOverdueCheckHoldsCursor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entries := []journal.Entry{resticOutput("c0", checkUnit, "load indexes", time.Now())}
		h := newResticHarness(t, entries, state.Backup{Since: time.Now()})
		stop := h.start(t)
		defer stop()

		time.Sleep(49 * time.Hour)
		synctest.Wait()
		var overdue int
		for _, m := range h.resticMessages() {
			if m.Title == "restic check: 아직 끝나지 않음" {
				overdue++
			}
		}
		if overdue != 1 {
			t.Fatalf("overdue check messages = %d, want 1", overdue)
		}
		if got := h.store.Saved(); len(got) != 0 {
			t.Errorf("saved = %v after the overdue report, want the cursor held", got)
		}

		time.Sleep(48 * time.Hour)
		synctest.Wait()
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c0"}) {
			t.Errorf("saved = %v after the run was dropped, want [c0]", got)
		}
	})
}

// TestResticOverdueBackupReplayedAfterRestart restarts the agent from the
// cursor that the overdue run held back. The finished run is then reported
// and recorded. The overdue alert is sent again, because the replay reaches
// entries more than maxRunTime after the run's first output before it reaches
// the run's end.
func TestResticOverdueBackupReplayedAfterRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := time.Now().Add(-60 * time.Hour)
		var entries []journal.Entry
		for i, l := range resticBackupOutput {
			entries = append(entries, resticOutput(fmt.Sprintf("b%d", i), backupUnit, l, at))
		}
		later := sshEntry("s0", "Accepted publickey for alice from 192.0.2.1 port 50000 ssh2: ED25519 SHA256:abc")
		later.Realtime = at.Add(49 * time.Hour)
		end := resticEnd("bend", backupUnit, restic.ResultSuccess, at.Add(50*time.Hour))
		entries = append(entries, later, end)

		h := newResticHarness(t, entries, state.Backup{Since: at})
		stop := h.start(t)
		defer stop()
		synctest.Wait()

		var titles []string
		for _, m := range h.resticMessages() {
			titles = append(titles, m.Title)
		}
		want := []string{"restic 백업: 아직 끝나지 않음", "restic 백업 완료"}
		if !reflect.DeepEqual(titles, want) {
			t.Errorf("restic titles = %v, want %v", titles, want)
		}
		wantBackup := state.Backup{Since: at.Add(50 * time.Hour), Snapshot: "127a8d8b", Host: "odyssey"}
		if got := h.backups.Get(); got != wantBackup {
			t.Errorf("backup = %+v, want %+v", got, wantBackup)
		}
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"bend"}) {
			t.Errorf("saved = %v, want the cursor after the run ended", got)
		}
	})
}

func TestResticSpoofedOutputLogged(t *testing.T) {
	e := resticOutput("b0", backupUnit, "snapshot deadbeef saved", time.Now())
	e.Fields["_UID"] = "1000"
	h := newResticHarness(t, []journal.Entry{e}, state.Backup{Since: time.Now()}, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return len(h.store.Saved()) == 1 })

	if !strings.Contains(h.logs.String(), "possible spoofed restic log") {
		t.Errorf("logs lack the spoofing warning:\n%s", h.logs.String())
	}
	if msgs := h.notifier.Messages(); len(msgs) != 0 {
		t.Errorf("messages = %+v, want none", msgs)
	}
}

func TestResticStaleNotifiedDuringRunningBackup(t *testing.T) {
	initial := state.Backup{Since: time.Now().Add(-27 * time.Hour), Snapshot: "50dd7c39"}
	entries := []journal.Entry{resticOutput("b0", backupUnit, "using parent snapshot 50dd7c39", time.Now())}
	h := newResticHarness(t, entries, initial, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return h.backups.Get().Stale })

	if msgs := h.resticMessages(); len(msgs) != 1 || msgs[0].Title != "restic 백업 누락" {
		t.Errorf("messages = %+v, want one missing backup alert", msgs)
	}
}

// gatedSource reports catching up only when the test closes caughtUp.
type gatedSource struct {
	*fakeSource
	caughtUp chan struct{}
}

func (s *gatedSource) CaughtUp() <-chan struct{} { return s.caughtUp }

func TestResticStaleWaitsForCatchUp(t *testing.T) {
	initial := state.Backup{Since: time.Now().Add(-27 * time.Hour), Snapshot: "50dd7c39"}
	h := newResticHarness(t, nil, initial, WithTickInterval(time.Millisecond))
	src := &gatedSource{fakeSource: h.src, caughtUp: make(chan struct{})}
	h.agent.source = src

	released := false
	h.run(t, func() bool {
		if !released {
			time.Sleep(20 * time.Millisecond)
			if msgs := h.notifier.Messages(); len(msgs) != 0 {
				t.Errorf("messages = %+v before catching up, want none", msgs)
			}
			close(src.caughtUp)
			released = true
		}
		return h.backups.Get().Stale
	})
	if msgs := h.resticMessages(); len(msgs) != 1 {
		t.Errorf("messages = %+v after catching up, want one", msgs)
	}
}

func TestResticUnresumedJournalMeasuresFromNow(t *testing.T) {
	before := time.Now()
	initial := state.Backup{Since: before.Add(-30 * time.Hour), Snapshot: "50dd7c39", Host: "odyssey", Stale: true}
	h := newResticHarness(t, nil, initial, WithTickInterval(time.Millisecond), WithUnresumedJournal(""))
	h.run(t, func() bool { return h.backups.Get() != initial })

	b := h.backups.Get()
	if b.Since.Before(before) || b.Stale || b.Snapshot != "50dd7c39" || b.Host != "odyssey" {
		t.Errorf("backup = %+v, want snapshot and host kept and measured from now", b)
	}
	time.Sleep(20 * time.Millisecond)
	if msgs := h.notifier.Messages(); len(msgs) != 0 {
		t.Errorf("messages = %+v, want none", msgs)
	}
}

func TestResticResumedJournalKeepsRecord(t *testing.T) {
	initial := state.Backup{Since: time.Now().Add(-30 * time.Hour), Snapshot: "50dd7c39"}
	h := newResticHarness(t, nil, initial, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return h.backups.Get().Stale })

	if b := h.backups.Get(); !b.Since.Equal(initial.Since) {
		t.Errorf("backup = %+v, want Since unchanged", b)
	}
}

func TestResticStaleWaitsForBacklog(t *testing.T) {
	// The agent was stopped for 30h. The journal it reads on start holds many
	// older entries and then a backup that finished 20h ago.
	now := time.Now()
	initial := state.Backup{Since: now.Add(-30 * time.Hour), Snapshot: "50dd7c39"}
	var entries []journal.Entry
	for i := range 300 {
		entries = append(entries, sshEntry(fmt.Sprintf("s%d", i), "Accepted publickey for alice from 192.0.2.1 port 50000 ssh2: ED25519 SHA256:abc"))
	}
	entries = append(entries, resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, now.Add(-20*time.Hour))...)
	h := newResticHarness(t, entries, initial, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return h.backups.Get().Snapshot == "127a8d8b" })

	var titles []string
	for _, m := range h.resticMessages() {
		titles = append(titles, m.Title)
	}
	if want := []string{"restic 백업 완료"}; !reflect.DeepEqual(titles, want) {
		t.Errorf("titles = %q, want %q", titles, want)
	}
}

func TestResticStaleWaitsForEndedRun(t *testing.T) {
	now := time.Now()
	initial := state.Backup{Since: now.Add(-30 * time.Hour), Snapshot: "50dd7c39"}
	entries := resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, now.Add(-20*time.Hour))
	h := newResticHarness(t, entries, initial, WithTickInterval(time.Millisecond))
	cfg := restic.DefaultBackupConfig()
	cfg.EndGrace = 50 * time.Millisecond
	backups, err := restic.NewCollector(cfg)
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	h.agent.backups = backups
	h.run(t, func() bool { return h.backups.Get().Snapshot == "127a8d8b" })

	if msgs := h.resticMessages(); len(msgs) != 1 || msgs[0].Title != "restic 백업 완료" {
		t.Errorf("messages = %+v, want only the finished backup", msgs)
	}
}

// cancelNotifier stops the agent while it sends the recovery alert.
type cancelNotifier struct {
	cancel context.CancelFunc
}

func (n *cancelNotifier) Notify(ctx context.Context, m notify.Message) error {
	if m.Title == "restic 백업 완료 (누락 해소)" {
		n.cancel()
		return ctx.Err()
	}
	return nil
}

func TestResticRecoveryKeptWhenNotDelivered(t *testing.T) {
	initial := state.Backup{Since: time.Now().Add(-30 * time.Hour), Snapshot: "50dd7c39", Stale: true}
	at := time.Now().Add(-time.Hour)
	h := newResticHarness(t, resticRun("b", backupUnit, resticBackupOutput, restic.ResultSuccess, at), initial)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.agent.notifier = &cancelNotifier{cancel: cancel}
	if err := h.agent.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := h.backups.Get(); got != initial {
		t.Errorf("backup = %+v, want %+v kept for the replay after a restart", got, initial)
	}
}

func TestResticRunInterruptedByReboot(t *testing.T) {
	out := resticOutput("b0", backupUnit, "using parent snapshot 50dd7c39", t0)
	out.Fields["_BOOT_ID"] = "1111"
	booted := sshEntry("s0", "Accepted publickey for alice from 192.0.2.1 port 50000 ssh2: ED25519 SHA256:abc")
	booted.Realtime = t0.Add(time.Hour)
	booted.Fields["_BOOT_ID"] = "2222"
	h := newResticHarness(t, []journal.Entry{out, booted}, state.Backup{Since: time.Now()})
	h.run(t, func() bool { return len(h.resticMessages()) == 1 })

	m := h.resticMessages()[0]
	if m.Title != "restic 백업: 재부팅으로 중단" || m.Severity != notify.SeverityWarning || fieldMap(m)["결과"] != "재부팅으로 중단" {
		t.Errorf("message = %+v", m)
	}
}

func TestResticInterruptedRunWithSnapshotNotRecorded(t *testing.T) {
	out := resticOutput("b0", backupUnit, "snapshot 50dd7c39 saved", t0)
	out.Fields["_BOOT_ID"] = "1111"
	booted := sshEntry("s0", "Accepted publickey for alice from 192.0.2.1 port 50000 ssh2: ED25519 SHA256:abc")
	booted.Realtime = t0.Add(time.Hour)
	booted.Fields["_BOOT_ID"] = "2222"
	initial := state.Backup{Since: time.Now()}
	h := newResticHarness(t, []journal.Entry{out, booted}, initial)
	h.run(t, func() bool { return len(h.resticMessages()) == 1 })

	if m := h.resticMessages()[0]; m.Title != "restic 백업: 재부팅으로 중단" {
		t.Errorf("title = %q, want the interruption", m.Title)
	}
	if got := h.backups.Get(); got != initial {
		t.Errorf("backup = %+v, want %+v unchanged", got, initial)
	}
}

func TestResticUnreadableRecordKept(t *testing.T) {
	store := &fakeBackups{loadErr: errors.New("input/output error")}
	h := newResticHarness(t, nil, state.Backup{}, WithTickInterval(time.Millisecond))
	h.backups = store
	h.agent.backupStore = store
	h.run(t, func() bool {
		time.Sleep(20 * time.Millisecond)
		return true
	})
	if store.saves != 0 {
		t.Errorf("saves = %d, want the unreadable record left alone", store.saves)
	}
	if !strings.Contains(h.logs.String(), "load last restic backup") {
		t.Errorf("logs lack the load error:\n%s", h.logs.String())
	}
}

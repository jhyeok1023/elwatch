package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/notify/discord"
	"github.com/jhyeok1023/elwatch/internal/state"
)

const day = 24 * time.Hour

// dailyRun is a finished dnf run that ends at t0 plus after.
type dailyRun struct {
	after time.Duration
	lines []string
}

var (
	// updatedReport lists a newer kernel than rocky10Report.
	updatedReport = replaceAll(rocky10Report, "264.25.1", "264.26.1")

	noUpdatesReport = []string{"No security updates needed, but 3 updates available"}
	garbledReport   = []string{"The following updates are available on 'h':", "garbage"}
)

func replaceAll(lines []string, old, new string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.ReplaceAll(l, old, new)
	}
	return out
}

// runEntries returns the journal entries of runs, whose invocation IDs are
// numbered from first.
func runEntries(runs []dailyRun, first int) []journal.Entry {
	var out []journal.Entry
	for i, r := range runs {
		id := fmt.Sprintf("%032x", first+i+1)
		for _, l := range r.lines {
			e := dnfEntry(fmt.Sprintf("r%d", i), l)
			e.Fields["_SYSTEMD_INVOCATION_ID"] = id
			e.Realtime = t0.Add(r.after)
			out = append(out, e)
		}
		fin := dnfFinished(fmt.Sprintf("fin%d", i))
		fin.Fields["INVOCATION_ID"] = id
		out = append(out, fin)
	}
	return out
}

// runAll processes runs to the end and returns the number of messages. A
// report that is not notified leaves its cursor to the tick.
func (h *harness) runAll(t *testing.T, runs []dailyRun) int {
	t.Helper()
	h.src.entries = runEntries(runs, h.runs)
	h.runs += len(runs)
	h.agent.tickInterval = time.Millisecond
	before := len(h.store.Saved())
	last := fmt.Sprintf("fin%d", len(runs)-1)
	h.run(t, func() bool {
		saved := h.store.Saved()
		return len(saved) > before && saved[len(saved)-1] == last
	})
	return len(h.notifier.Messages())
}

func TestRepeatedReports(t *testing.T) {
	tests := []struct {
		name string
		runs []dailyRun
		want int
	}{
		{"unchanged", []dailyRun{{0, rocky10Report}, {day, rocky10Report}, {2 * day, rocky10Report}}, 1},
		{"changed", []dailyRun{{0, rocky10Report}, {day, updatedReport}, {2 * day, updatedReport}}, 2},
		{"changed back", []dailyRun{{0, rocky10Report}, {day, updatedReport}, {2 * day, rocky10Report}}, 3},
		{"day 6, late run", []dailyRun{{0, rocky10Report}, {6*day + time.Hour, rocky10Report}}, 1},
		{"day 7, early run", []dailyRun{{0, rocky10Report}, {7*day - time.Hour, rocky10Report}}, 2},
		{"reminder restarts interval", []dailyRun{{0, rocky10Report}, {7 * day, rocky10Report}, {8 * day, rocky10Report}}, 2},
		{"resolved in between", []dailyRun{{0, rocky10Report}, {day, noUpdatesReport}, {2 * day, rocky10Report}}, 2},
		{"clock set back", []dailyRun{{0, rocky10Report}, {-day, rocky10Report}}, 2},
		{"unparsable always sent", []dailyRun{{0, garbledReport}, {day, garbledReport}}, 2},
		{"unparsable keeps record", []dailyRun{{0, rocky10Report}, {day, garbledReport}, {2 * day, rocky10Report}}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			if got := h.runAll(t, tt.runs); got != tt.want {
				t.Errorf("got %d messages, want %d", got, tt.want)
			}
		})
	}
}

func TestDroppedReportRepeatedNextRun(t *testing.T) {
	h := newHarness(t, nil)
	for range maxAttempts {
		h.notifier.failures = append(h.notifier.failures, &discord.StatusError{StatusCode: 400})
	}
	if got := h.runAll(t, []dailyRun{{0, rocky10Report}}); got != 0 {
		t.Fatalf("got %d messages, want 0", got)
	}
	if h.notices.notice != (state.Notice{}) {
		t.Errorf("undelivered notice recorded: %+v", h.notices.notice)
	}
	if got := h.runAll(t, []dailyRun{{day, rocky10Report}}); got != 1 {
		t.Errorf("got %d messages after next run, want 1", got)
	}
}

func TestNoticeSurvivesRestart(t *testing.T) {
	first := newHarness(t, nil)
	first.runAll(t, []dailyRun{{0, rocky10Report}})

	second := newHarness(t, nil)
	second.notices.notice = first.notices.notice
	if got := second.runAll(t, []dailyRun{{day, rocky10Report}}); got != 0 {
		t.Errorf("got %d messages after restart, want 0", got)
	}
}

func TestNoticeLoadFailureStillNotifies(t *testing.T) {
	h := newHarness(t, nil)
	h.notices.loadErr = state.ErrCorrupt
	if got := h.runAll(t, []dailyRun{{0, rocky10Report}}); got != 1 {
		t.Errorf("got %d messages, want 1", got)
	}
}

func TestNoticeSaveFailureStillSuppresses(t *testing.T) {
	h := newHarness(t, nil)
	h.notices.saveErr = errors.New("disk full")
	if got := h.runAll(t, []dailyRun{{0, rocky10Report}, {day, rocky10Report}}); got != 1 {
		t.Errorf("got %d messages, want 1", got)
	}
	if !strings.Contains(h.logs.String(), "disk full") {
		t.Errorf("save failure not logged: %q", h.logs.String())
	}
}

type notifierFunc func(context.Context, notify.Message) error

func (f notifierFunc) Notify(ctx context.Context, m notify.Message) error { return f(ctx, m) }

func TestNoticeRecordedWhenStoppedAfterDelivery(t *testing.T) {
	h := newHarness(t, runEntries([]dailyRun{{0, rocky10Report}}, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.agent.notifier = notifierFunc(func(context.Context, notify.Message) error {
		cancel()
		return nil
	})
	if err := h.agent.Run(ctx); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}

	restarted := newHarness(t, nil)
	restarted.notices.notice = h.notices.notice
	if got := restarted.runAll(t, []dailyRun{{0, rocky10Report}}); got != 0 {
		t.Errorf("got %d messages after replay, want 0", got)
	}
}

package agent

import (
	"context"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
)

// feedSource is a Source whose entries the test supplies while the agent
// runs, so that entries can arrive at different times.
type feedSource struct {
	entries  chan journal.Entry
	caughtUp chan struct{}
}

func newFeedSource() *feedSource {
	s := &feedSource{entries: make(chan journal.Entry, 64), caughtUp: make(chan struct{})}
	close(s.caughtUp)
	return s
}

func (s *feedSource) CaughtUp() <-chan struct{} { return s.caughtUp }

func (s *feedSource) Next(ctx context.Context) (journal.Entry, error) {
	select {
	case e := <-s.entries:
		return e, nil
	case <-ctx.Done():
		return journal.Entry{}, ctx.Err()
	}
}

// TestLateOutputAfterSuccessMessage reproduces journald storing the last
// lines of dnf-automatic's output after systemd's completion message: the
// report must include them, and nothing may be sent for the run afterwards.
func TestLateOutputAfterSuccessMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		col, err := secupdate.NewCollector(secupdate.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		src := newFeedSource()
		h := newHarness(t, nil, WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		h.agent.updates, h.agent.source = col, src
		stop := h.start(t)
		defer stop()

		const late = 4
		run := dnfRun("d")
		for _, e := range run[:len(run)-late] {
			src.entries <- e
		}
		src.entries <- dnfFinished("fin")
		synctest.Wait()
		for _, e := range run[len(run)-late:] {
			src.entries <- e
		}
		synctest.Wait()

		time.Sleep(defaultTickInterval)
		synctest.Wait()
		if got := h.notifier.Messages(); len(got) != 0 {
			t.Fatalf("got %d messages within the end grace, want 0: %+v", len(got), got)
		}
		if got := h.store.Saved(); len(got) != 0 {
			t.Errorf("cursor saved within the end grace: %v", got)
		}

		time.Sleep(2 * defaultTickInterval)
		synctest.Wait()
		msgs := h.notifier.Messages()
		if len(msgs) != 1 || msgs[0].Title != "보안 업데이트 2개" {
			t.Fatalf("messages after the end grace = %+v, want one security update report", msgs)
		}
		if want := []string{run[len(run)-1].Cursor}; !reflect.DeepEqual(h.store.Saved(), want) {
			t.Errorf("saved = %v, want %v", h.store.Saved(), want)
		}

		ghost := dnfEntry("ghost", "Upgrade  1 Package")
		src.entries <- ghost
		synctest.Wait()
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if got := h.notifier.Messages(); len(got) != 1 {
			t.Errorf("got %d messages after a line of the reported run, want still 1: %+v", len(got), got)
		}
		if got := h.store.Saved(); len(got) != 2 || got[1] != "ghost" {
			t.Errorf("saved = %v, want the late line's cursor saved too", got)
		}
	})
}

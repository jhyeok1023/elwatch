package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/notify/discord"
)

const outage = time.Hour

// failFor makes every notification fail until d has passed.
func (h *harness) failFor(d time.Duration) {
	end := time.Now().Add(d)
	h.agent.notifier = notifierFunc(func(ctx context.Context, m notify.Message) error {
		if time.Now().Before(end) {
			return errors.New("connection refused")
		}
		return h.notifier.Notify(ctx, m)
	})
}

// start runs the agent in the current synctest bubble. The returned function
// cancels it and waits for Run to return.
func (h *harness) start(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- h.agent.Run(ctx) }()
	return func() {
		t.Helper()
		canceled := time.Now()
		cancel()
		if err := <-errc; err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
		if d := time.Since(canceled); d != 0 {
			t.Errorf("Run returned %v after cancellation, want immediately", d)
		}
	}
}

func TestOutageHoldsCursorUntilDelivered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, loginEntries(), WithSleep(sleepContext))
		h.failFor(outage)
		stop := h.start(t)

		time.Sleep(outage - time.Second)
		synctest.Wait()
		if got := h.store.Saved(); len(got) != 0 {
			t.Errorf("cursor saved during outage: %v", got)
		}

		time.Sleep(2 * maxBackoff)
		synctest.Wait()
		if n := len(h.notifier.Messages()); n != 1 {
			t.Errorf("got %d messages after outage, want 1", n)
		}
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1"}) {
			t.Errorf("saved = %v, want [c1]", got)
		}
		stop()
	})
}

func TestRetriesBeyondMaxAttempts(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"network", errors.New("connection refused")},
		{"302", &discord.StatusError{StatusCode: 302}},
		{"401", &discord.StatusError{StatusCode: 401}},
		{"403", &discord.StatusError{StatusCode: 403}},
		{"404", fmt.Errorf("notify: %w", &discord.StatusError{StatusCode: 404})},
		{"408", &discord.StatusError{StatusCode: 408}},
		{"429", &discord.RateLimitError{RetryAfter: time.Second}},
		{"500", &discord.StatusError{StatusCode: 500}},
		{"503", &discord.StatusError{StatusCode: 503}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const failures = 4 * maxAttempts
			h := newHarness(t, loginEntries())
			h.notifier.failures = slices.Repeat([]error{tt.err}, failures)
			h.run(t, func() bool { return len(h.store.Saved()) == 1 })

			if got := h.notifier.Calls(); got != failures+1 {
				t.Errorf("attempts = %d, want %d", got, failures+1)
			}
			if n := len(h.notifier.Messages()); n != 1 {
				t.Errorf("got %d messages, want 1", n)
			}
			if got := slices.Max(h.sleeper.Delays()); got > maxBackoff {
				t.Errorf("longest delay = %v, want at most %v", got, maxBackoff)
			}
		})
	}
}

func TestRejectedMessageDoesNotBlockNext(t *testing.T) {
	for _, code := range []int{400, 413} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			h := newHarness(t, []journal.Entry{
				sshEntry("c1", "Accepted publickey for alice from 192.0.2.7 port 1 ssh2"),
				sshEntry("c2", "Accepted publickey for bob from 192.0.2.7 port 2 ssh2"),
			})
			h.notifier.failures = slices.Repeat([]error{&discord.StatusError{StatusCode: code}}, maxAttempts)
			h.run(t, func() bool { return len(h.store.Saved()) == 2 })

			if got := h.notifier.Calls(); got != maxAttempts+1 {
				t.Errorf("attempts = %d, want %d", got, maxAttempts+1)
			}
			msgs := h.notifier.Messages()
			if len(msgs) != 1 || fieldMap(msgs[0])["사용자"] != "bob" {
				t.Errorf("messages = %+v, want only bob's login", msgs)
			}
		})
	}
}

func TestOutageDoesNotUseUpRejections(t *testing.T) {
	h := newHarness(t, loginEntries())
	h.notifier.failures = append(
		slices.Repeat([]error{errors.New("connection refused")}, 2*maxAttempts),
		&discord.StatusError{StatusCode: 400},
	)
	h.run(t, func() bool { return len(h.store.Saved()) == 1 })
	if n := len(h.notifier.Messages()); n != 1 {
		t.Errorf("got %d messages, want 1", n)
	}
}

func TestCancelDuringOutageLeavesCursorUnsaved(t *testing.T) {
	tests := []struct {
		name    string
		entries []journal.Entry
	}{
		{"login", loginEntries()},
		{"finished run", append(dnfRun("d"), dnfFinished("fin"))},
		{"idle run flushed by ticker", dnfRun("d")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t, tt.entries, WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
				attempts := 0
				h.agent.notifier = notifierFunc(func(context.Context, notify.Message) error {
					attempts++
					return errors.New("connection refused")
				})
				stop := h.start(t)
				time.Sleep(outage)
				synctest.Wait()
				stop()

				if attempts <= maxAttempts {
					t.Errorf("attempts = %d, want more than %d", attempts, maxAttempts)
				}
				if got := h.store.Saved(); len(got) != 0 {
					t.Errorf("saved = %v, want none", got)
				}
			})
		})
	}
}

func TestOutageDuringRunKeepsReportWhole(t *testing.T) {
	run := dnfRun("d")
	login := sshEntry("c1", "Accepted publickey for alice from 192.0.2.7 port 1 ssh2")
	const split = 7
	entries := slices.Concat(run[:split], []journal.Entry{login}, run[split:], []journal.Entry{dnfFinished("fin")})

	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, entries, WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		h.failFor(outage)
		stop := h.start(t)
		time.Sleep(2 * outage)
		synctest.Wait()
		stop()

		msgs := h.notifier.Messages()
		if len(msgs) != 2 {
			t.Fatalf("got %d messages, want a login and one report: %+v", len(msgs), msgs)
		}
		if got, want := msgs[1].Title, "보안 업데이트 2개"; got != want {
			t.Errorf("report title = %q, want %q", got, want)
		}
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"fin"}) {
			t.Errorf("saved = %v, want [fin]", got)
		}
	})
}

func TestTickAfterOutageKeepsRunBuffered(t *testing.T) {
	entries := append(dnfRun("d"), loginEntries()...)
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, entries, WithSleep(sleepContext), WithTickInterval(time.Second))
		h.failFor(outage)
		stop := h.start(t)
		for len(h.notifier.Messages()) == 0 {
			time.Sleep(time.Second)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if n := len(h.notifier.Messages()); n != 1 {
			t.Errorf("got %d messages shortly after outage, want only the login", n)
		}

		time.Sleep(time.Minute)
		synctest.Wait()
		if n := len(h.notifier.Messages()); n != 2 {
			t.Errorf("got %d messages after the idle timeout, want 2", n)
		}
		stop()
	})
}

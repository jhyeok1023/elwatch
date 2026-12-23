package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jhyeok1023/elwatch/internal/heartbeat"
	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/notify/discord"
)

type beat struct {
	kind string
	at   time.Time
}

type fakeHeartbeat struct {
	mu    sync.Mutex
	beats []beat
	err   error
}

func (f *fakeHeartbeat) record(kind string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beats = append(f.beats, beat{kind, time.Now()})
	return f.err
}

func (f *fakeHeartbeat) Ping(context.Context) error { return f.record("ping") }
func (f *fakeHeartbeat) Fail(context.Context) error { return f.record("fail") }

func (f *fakeHeartbeat) Beats() []beat {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]beat(nil), f.beats...)
}

func kinds(bs []beat) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.kind
	}
	return out
}

func count(bs []beat, kind string) int {
	n := 0
	for _, b := range bs {
		if b.kind == kind {
			n++
		}
	}
	return n
}

// checkSpacing fails if two consecutive beats are closer than the heartbeat
// interval.
func checkSpacing(t *testing.T, bs []beat) {
	t.Helper()
	for i := 1; i < len(bs); i++ {
		if gap := bs[i].at.Sub(bs[i-1].at); gap < heartbeatInterval {
			t.Errorf("beat %d (%s) came %v after beat %d, want at least %v", i, bs[i].kind, gap, i-1, heartbeatInterval)
		}
	}
}

func newHeartbeatHarness(t *testing.T, entries []journal.Entry) (*harness, *fakeHeartbeat) {
	t.Helper()
	hb := &fakeHeartbeat{}
	h := newHarness(t, entries, WithSleep(sleepContext), WithTickInterval(defaultTickInterval), WithHeartbeat(hb))
	return h, hb
}

func TestHeartbeatFirstPingAfterInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, nil)
		start := time.Now()
		stop := h.start(t)
		time.Sleep(heartbeatInterval - time.Second)
		synctest.Wait()
		if got := hb.Beats(); len(got) != 0 {
			t.Fatalf("kinds = %v before %v, want none", kinds(got), heartbeatInterval)
		}
		time.Sleep(defaultTickInterval)
		synctest.Wait()
		got := hb.Beats()
		if len(got) != 1 || got[0].kind != "ping" || got[0].at.Sub(start) < heartbeatInterval {
			t.Errorf("beats = %+v, want one ping %v after start", got, heartbeatInterval)
		}
		stop()
	})
}

func TestHeartbeatPeriodicPing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, nil)
		stop := h.start(t)
		time.Sleep(3*time.Minute + time.Second)
		synctest.Wait()
		got := hb.Beats()
		if want := 3; len(got) != want || count(got, "ping") != want {
			t.Errorf("kinds = %v, want %d pings", kinds(got), want)
		}
		checkSpacing(t, got)
		stop()
	})
}

func TestHeartbeatShortOutageSendsNoFail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, loginEntries())
		h.failFor(30 * time.Second)
		stop := h.start(t)
		time.Sleep(50 * time.Second)
		synctest.Wait()
		if n := len(h.notifier.Messages()); n != 1 {
			t.Fatalf("got %d messages, want 1", n)
		}
		if got := hb.Beats(); len(got) != 0 {
			t.Errorf("kinds = %v, want none", kinds(got))
		}
		stop()
	})
}

func TestHeartbeatFailDuringLongOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, loginEntries())
		start := time.Now()
		h.failFor(outage)
		stop := h.start(t)
		time.Sleep(outage - time.Second)
		synctest.Wait()

		got := hb.Beats()
		if len(got) == 0 || got[0].kind != "fail" {
			t.Fatalf("kinds = %v, want fails", kinds(got))
		}
		if d := got[0].at.Sub(start); d < stalledAfter {
			t.Errorf("first fail after %v, want at least %v", d, stalledAfter)
		}
		if n := count(got, "ping"); n != 0 {
			t.Errorf("got %d pings during the outage, want 0", n)
		}
		if n := count(got, "fail"); n > int(outage/heartbeatInterval) {
			t.Errorf("got %d fails in %v, want at most one per %v", n, outage, heartbeatInterval)
		}
		checkSpacing(t, got)

		// Delivery resumes within maxBackoff of the end of the outage, and the
		// next regular ping follows within a heartbeat interval and a tick.
		recoveryBound := maxBackoff + heartbeatInterval + defaultTickInterval
		time.Sleep(recoveryBound)
		synctest.Wait()
		got = hb.Beats()
		last := got[len(got)-1]
		if last.kind != "ping" {
			t.Fatalf("kinds = %v, want a ping after recovery", kinds(got))
		}
		if d := last.at.Sub(start); d < outage || d > outage+recoveryBound {
			t.Errorf("recovery ping at %v, want within %v after the outage ends at %v", d, recoveryBound, outage)
		}
		if n := len(h.notifier.Messages()); n != 1 {
			t.Errorf("got %d messages, want 1", n)
		}
		checkSpacing(t, got)
		stop()
	})
}

func TestHeartbeatRecoversAfterDroppedMessage(t *testing.T) {
	entries := []journal.Entry{
		sshEntry("c1", "Accepted publickey for alice from 192.0.2.7 port 1 ssh2"),
		sshEntry("c2", "Accepted publickey for bob from 192.0.2.7 port 2 ssh2"),
	}
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, entries)
		start := time.Now()
		var delivered time.Time
		h.agent.notifier = notifierFunc(func(ctx context.Context, m notify.Message) error {
			switch {
			case time.Since(start) < 3*time.Minute:
				return errors.New("connection refused")
			case fieldMap(m)["사용자"] == "alice":
				return &discord.StatusError{StatusCode: 400}
			}
			delivered = time.Now()
			return h.notifier.Notify(ctx, m)
		})
		stop := h.start(t)
		time.Sleep(10 * time.Minute)
		synctest.Wait()

		got := hb.Beats()
		i := slices.IndexFunc(got, func(b beat) bool { return b.kind == "ping" })
		if i < 1 || got[i-1].kind != "fail" {
			t.Fatalf("kinds = %v, want fails then a ping", kinds(got))
		}
		if d := got[i].at.Sub(delivered); d < 0 || d > heartbeatInterval+defaultTickInterval {
			t.Errorf("first ping %v after bob's login was delivered, want within %v", d, heartbeatInterval+defaultTickInterval)
		}
		checkSpacing(t, got)
		if msgs := h.notifier.Messages(); len(msgs) != 1 || fieldMap(msgs[0])["사용자"] != "bob" {
			t.Errorf("messages = %+v, want only bob's login", msgs)
		}
		stop()
	})
}

func TestHeartbeatErrorsDoNotBlockNotifications(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantLogs []string
	}{
		{"network", errors.New("connection refused"), []string{"send heartbeat failed"}},
		{"not found", &heartbeat.StatusError{StatusCode: 404}, []string{"send heartbeat failed", "ping URL is probably wrong"}},
		{"unknown check", heartbeat.ErrCheckNotFound, []string{"send heartbeat failed", "ping URL is probably wrong"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, hb := newHeartbeatHarness(t, loginEntries())
				hb.err = tt.err
				h.failFor(2 * time.Minute)
				stop := h.start(t)
				time.Sleep(5 * time.Minute)
				synctest.Wait()

				if n := len(h.notifier.Messages()); n != 1 {
					t.Errorf("got %d messages, want 1", n)
				}
				if got := h.store.Saved(); len(got) != 1 {
					t.Errorf("saved = %v, want one cursor", got)
				}
				logs := h.logs.String()
				for _, want := range tt.wantLogs {
					if !strings.Contains(logs, want) {
						t.Errorf("logs do not contain %q:\n%s", want, logs)
					}
				}
				stop()
			})
		})
	}
}

func TestHeartbeatNothingAfterShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, loginEntries())
		h.failFor(outage)
		stop := h.start(t)
		time.Sleep(2 * stalledAfter)
		synctest.Wait()
		before := len(hb.Beats())
		if before == 0 {
			t.Fatal("no fail sent before shutdown")
		}
		stop()
		if got := hb.Beats(); len(got) != before {
			t.Errorf("kinds = %v, want no beat after shutdown", kinds(got[before:]))
		}
	})
}

func TestHeartbeatFailAfterConsecutiveDrops(t *testing.T) {
	var entries []journal.Entry
	for _, c := range []string{"c1", "c2", "c3"} {
		entries = append(entries, sshEntry(c, "Accepted publickey for alice from 192.0.2.7 port 1 ssh2"))
	}
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, entries)
		h.agent.notifier = notifierFunc(func(context.Context, notify.Message) error {
			return &discord.StatusError{StatusCode: 400}
		})
		stop := h.start(t)
		time.Sleep(10 * time.Minute)
		synctest.Wait()

		got := hb.Beats()
		if len(got) == 0 || count(got, "ping") != 0 {
			t.Fatalf("kinds = %v, want fails only", kinds(got))
		}
		checkSpacing(t, got)
		stop()
	})
}

func TestHeartbeatSingleDropSendsNoFail(t *testing.T) {
	entries := []journal.Entry{sshEntry("c1", "Accepted publickey for alice from 192.0.2.7 port 1 ssh2")}
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, entries)
		h.agent.notifier = notifierFunc(func(context.Context, notify.Message) error {
			return &discord.StatusError{StatusCode: 400}
		})
		stop := h.start(t)
		time.Sleep(5 * time.Minute)
		synctest.Wait()

		if got := hb.Beats(); count(got, "fail") != 0 || count(got, "ping") == 0 {
			t.Errorf("kinds = %v, want pings only", kinds(got))
		}
		stop()
	})
}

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

// dropMessages gives up n notifications in a row at the harness clock.
func dropMessages(t *testing.T, h *harness, n int) {
	t.Helper()
	h.notifier.failures = slices.Repeat([]error{&discord.StatusError{StatusCode: 400}}, n*maxAttempts)
	for range n {
		if h.agent.send(context.Background(), notify.Message{Title: "t"}) {
			t.Fatal("send delivered a message that was rejected")
		}
	}
}

// tickAt moves the harness clock to offset and runs one heartbeat tick. It
// returns the kind of the beat sent, or "" if none was due.
func tickAt(h *harness, hb *fakeHeartbeat, offset time.Duration) string {
	h.setOffset(offset)
	before := len(hb.Beats())
	h.agent.tickHeartbeat(context.Background())
	if got := hb.Beats(); len(got) > before {
		return got[len(got)-1].kind
	}
	return ""
}

func newDecayHarness(t *testing.T) (*harness, *fakeHeartbeat) {
	t.Helper()
	hb := &fakeHeartbeat{}
	return newHarness(t, nil, WithHeartbeat(hb)), hb
}

func TestHeartbeatFailDecaysAfterLastDrop(t *testing.T) {
	var entries []journal.Entry
	for _, c := range []string{"c1", "c2", "c3"} {
		entries = append(entries, sshEntry(c, "Accepted publickey for alice from 192.0.2.7 port 1 ssh2"))
	}
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, entries)
		var lastDrop time.Time
		h.agent.notifier = notifierFunc(func(context.Context, notify.Message) error {
			lastDrop = time.Now()
			return &discord.StatusError{StatusCode: 400}
		})
		stop := h.start(t)
		time.Sleep(2*time.Hour + 10*time.Minute)
		synctest.Wait()

		got := hb.Beats()
		release := lastDrop.Add(droppedFailureDecay)
		var fails, pings int
		for _, b := range got {
			switch {
			case b.kind == "fail" && b.at.Before(release):
				fails++
			case b.kind == "ping" && !b.at.Before(release):
				pings++
			default:
				t.Errorf("%s at %v after the last drop, want fail before %v and ping after", b.kind, b.at.Sub(lastDrop), droppedFailureDecay)
			}
		}
		if fails == 0 || pings == 0 {
			t.Errorf("kinds = %v, want fails and then pings", kinds(got))
		}
		if first := slices.IndexFunc(got, func(b beat) bool { return b.kind == "ping" }); first >= 0 {
			if d := got[first].at.Sub(release); d > heartbeatInterval+defaultTickInterval {
				t.Errorf("first ping %v after the decay, want within %v", d, heartbeatInterval+defaultTickInterval)
			}
		}
		if logs := h.logs.String(); !strings.Contains(logs, "level=INFO") || !strings.Contains(logs, "dropped notifications expired") {
			t.Errorf("logs do not report the decay:\n%s", logs)
		}
		checkSpacing(t, got)
		stop()
	})
}

func TestDroppedFailureDecayBoundary(t *testing.T) {
	for _, tt := range []struct {
		at   time.Duration
		want string
	}{
		{heartbeatInterval, "fail"},
		{droppedFailureDecay - time.Minute, "fail"},
		{droppedFailureDecay - time.Second, "fail"},
		{droppedFailureDecay, "ping"},
	} {
		t.Run(tt.at.String(), func(t *testing.T) {
			h, hb := newDecayHarness(t)
			dropMessages(t, h, droppedFailureAfter)
			if got := tickAt(h, hb, tt.at); got != tt.want {
				t.Errorf("beat = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDroppedFailureDecayCountsFromLastDrop(t *testing.T) {
	h, hb := newDecayHarness(t)
	dropMessages(t, h, droppedFailureAfter)
	if got := tickAt(h, hb, heartbeatInterval); got != "fail" {
		t.Fatalf("beat = %q, want fail", got)
	}

	// Another drop 50 minutes in extends the period to an hour after it.
	h.setOffset(50 * time.Minute)
	dropMessages(t, h, 1)
	steps := []struct {
		at   time.Duration
		want string
	}{
		{droppedFailureDecay + 10*time.Minute, "fail"},
		{50*time.Minute + droppedFailureDecay - heartbeatInterval, "fail"},
		{50*time.Minute + droppedFailureDecay, "ping"},
	}
	for _, s := range steps {
		if got := tickAt(h, hb, s.at); got != s.want {
			t.Errorf("beat at %v = %q, want %q", s.at, got, s.want)
		}
	}
}

func TestDroppedBelowThresholdDoesNotAddUpAfterDecay(t *testing.T) {
	h, hb := newDecayHarness(t)
	dropMessages(t, h, droppedFailureAfter-1)
	h.setOffset(droppedFailureDecay)
	dropMessages(t, h, 1)
	if got := tickAt(h, hb, droppedFailureDecay+heartbeatInterval); got != "ping" {
		t.Errorf("beat = %q, want ping: drops an hour apart are not in a row", got)
	}
}

func TestDroppedFailureEndsAtOnceOnDelivery(t *testing.T) {
	h, hb := newDecayHarness(t)
	dropMessages(t, h, droppedFailureAfter)
	if got := tickAt(h, hb, heartbeatInterval); got != "fail" {
		t.Fatalf("beat = %q, want fail", got)
	}
	h.setOffset(10 * time.Minute)
	if !h.agent.send(context.Background(), notify.Message{Title: "t"}) {
		t.Fatal("send did not deliver")
	}
	if got := tickAt(h, hb, 10*time.Minute+heartbeatInterval); got != "ping" {
		t.Errorf("beat = %q, want ping right after a delivery", got)
	}
}

func TestDroppedFailureIgnoresClockSetBack(t *testing.T) {
	h, hb := newDecayHarness(t)
	h.setOffset(3 * time.Hour)
	dropMessages(t, h, droppedFailureAfter)
	// Forget the heartbeat sent by the third drop, which a clock set back
	// also holds up, so that only the expiry of the drops is tested.
	h.agent.lastHeartbeat = time.Time{}

	// A last drop later than now is not trusted: the period is measured
	// again from now, so that it neither ends at once nor lasts longer.
	steps := []struct {
		at   time.Duration
		want string
	}{
		{time.Hour, "fail"},
		{time.Hour + droppedFailureDecay - heartbeatInterval, "fail"},
		{time.Hour + droppedFailureDecay, "ping"},
	}
	for _, s := range steps {
		if got := tickAt(h, hb, s.at); got != s.want {
			t.Errorf("beat at %v = %q, want %q", s.at, got, s.want)
		}
	}
}

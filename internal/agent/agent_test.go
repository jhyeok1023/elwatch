package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/notify/discord"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/state"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

const (
	invID   = "0123456789abcdef0123456789abcdef"
	dnfUnit = "dnf-automatic-notifyonly.service"
)

var t0 = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

// rocky10Report is dnf-automatic-notifyonly output captured on Rocky Linux 10.
var rocky10Report = []string{
	"Last metadata expiration check: 2:26:44 ago on Tue 15 Dec 2026 11:30:36 AM KST.",
	"The following updates are available on 'odyssey':",
	"================================================================================",
	" Package                 Arch      Version                      Repo       Size",
	"================================================================================",
	"Installing:",
	" kernel                  x86_64    6.12.0-264.25.1.el10_3       baseos    1.5 M",
	"Upgrading:",
	" kernel-tools            x86_64    6.12.0-264.25.1.el10_3       baseos    2.1 M",
	"Transaction Summary",
	"================================================================================",
	"Install  1 Package",
	"Upgrade  1 Package",
}

type fakeSource struct {
	mu       sync.Mutex
	entries  []journal.Entry
	err      error
	caughtUp chan struct{}
	once     sync.Once
	closed   bool
}

func (s *fakeSource) CaughtUp() <-chan struct{} {
	s.once.Do(func() { s.caughtUp = make(chan struct{}) })
	return s.caughtUp
}

// markCaughtUp closes the CaughtUp channel; s.mu must be held.
func (s *fakeSource) markCaughtUp() {
	s.CaughtUp()
	if !s.closed {
		s.closed = true
		close(s.caughtUp)
	}
}

func (s *fakeSource) Next(ctx context.Context) (journal.Entry, error) {
	s.mu.Lock()
	if len(s.entries) > 0 {
		e := s.entries[0]
		s.entries = s.entries[1:]
		s.mu.Unlock()
		return e, nil
	}
	err := s.err
	s.markCaughtUp()
	s.mu.Unlock()
	if err != nil {
		return journal.Entry{}, err
	}
	<-ctx.Done()
	return journal.Entry{}, ctx.Err()
}

type fakeStore struct {
	mu    sync.Mutex
	saved []string
	err   error
}

func (s *fakeStore) Save(c string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.saved = append(s.saved, c)
	return nil
}

func (s *fakeStore) Saved() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.saved...)
}

type fakeNotices struct {
	notice  state.Notice
	loadErr error
	saveErr error
}

func (s *fakeNotices) LoadNotice() (state.Notice, error) { return s.notice, s.loadErr }

func (s *fakeNotices) SaveNotice(n state.Notice) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.notice = n
	return nil
}

type fakeNotifier struct {
	mu       sync.Mutex
	failures []error
	calls    int
	msgs     []notify.Message
}

func (n *fakeNotifier) Notify(_ context.Context, m notify.Message) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls++
	if len(n.failures) > 0 {
		err := n.failures[0]
		n.failures = n.failures[1:]
		return err
	}
	n.msgs = append(n.msgs, m)
	return nil
}

func (n *fakeNotifier) Messages() []notify.Message {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]notify.Message(nil), n.msgs...)
}

func (n *fakeNotifier) Calls() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.calls
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fakeSleeper struct {
	mu     sync.Mutex
	delays []time.Duration
}

func (s *fakeSleeper) Sleep(_ context.Context, d time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delays = append(s.delays, d)
	return nil
}

func (s *fakeSleeper) Delays() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.delays...)
}

type harness struct {
	src      *fakeSource
	store    *fakeStore
	notices  *fakeNotices
	notifier *fakeNotifier
	sleeper  *fakeSleeper
	logs     *syncBuffer
	offset   time.Duration
	mu       sync.Mutex
	agent    *Agent
}

func (h *harness) setOffset(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.offset = d
}

func newHarness(t *testing.T, entries []journal.Entry, opts ...Option) *harness {
	t.Helper()
	// Without an end grace, finished runs are reported on the entry that ends
	// them instead of on a later tick.
	cfg := secupdate.DefaultConfig()
	cfg.EndGrace = 0
	col, err := secupdate.NewCollector(cfg)
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}
	h := &harness{
		src:      &fakeSource{entries: entries},
		store:    &fakeStore{},
		notices:  &fakeNotices{},
		notifier: &fakeNotifier{},
		sleeper:  &fakeSleeper{},
		logs:     &syncBuffer{},
	}
	logger := slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	all := append([]Option{
		WithTickInterval(time.Hour),
		WithSleep(h.sleeper.Sleep),
		WithClock(func() time.Time {
			h.mu.Lock()
			defer h.mu.Unlock()
			return time.Now().Add(h.offset)
		}),
	}, opts...)
	h.agent = New(sshlogin.NewParser(sshlogin.DefaultConfig()), col, unitfail.NewParser(unitfail.DefaultConfig()), h.src, h.store, h.notices, h.notifier, logger, all...)
	return h
}

// run starts the agent, waits until cond holds, then cancels it and checks
// that Run returns nil.
func (h *harness) run(t *testing.T, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- h.agent.Run(ctx) }()

	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case err := <-errc:
			t.Fatalf("Run returned early: %v", err)
		case <-deadline:
			t.Fatal("condition not reached")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if err := <-errc; err != nil {
		t.Errorf("Run = %v, want nil", err)
	}
}

const testKeyFP = "SHA256:AbCdEfGhIjKlMnOpQrStUvWxYz0123456789+/AbCdE"

func sshEntry(cursor, msg string) journal.Entry {
	return journal.Entry{
		Cursor:   cursor,
		Realtime: t0,
		Fields: map[string]string{
			"MESSAGE":       msg,
			"_UID":          "0",
			"_SYSTEMD_UNIT": "sshd.service",
			"_COMM":         "sshd-session",
			"_EXE":          "/usr/libexec/openssh/sshd-session",
			"_HOSTNAME":     "odyssey",
		},
	}
}

func dnfEntry(cursor, msg string) journal.Entry {
	return journal.Entry{
		Cursor:   cursor,
		Realtime: t0,
		Fields: map[string]string{
			"MESSAGE":                msg,
			"_UID":                   "0",
			"_SYSTEMD_UNIT":          dnfUnit,
			"_COMM":                  "dnf-automatic",
			"_TRANSPORT":             "stdout",
			"_SYSTEMD_INVOCATION_ID": invID,
			"_HOSTNAME":              "odyssey",
		},
	}
}

func dnfFinished(cursor string) journal.Entry {
	return journal.Entry{
		Cursor:   cursor,
		Realtime: t0,
		Fields: map[string]string{
			"MESSAGE":       dnfUnit + ": Deactivated successfully.",
			"MESSAGE_ID":    "7ad2d189f7e94e70a38c781354912448",
			"_SYSTEMD_UNIT": "init.scope",
			"_PID":          "1",
			"_UID":          "0",
			"_COMM":         "systemd",
			"UNIT":          dnfUnit,
			"INVOCATION_ID": invID,
		},
	}
}

func dnfRun(prefix string) []journal.Entry {
	var es []journal.Entry
	for i, l := range rocky10Report {
		es = append(es, dnfEntry(fmt.Sprintf("%s%d", prefix, i), l))
	}
	return es
}

func fieldMap(m notify.Message) map[string]string {
	out := make(map[string]string)
	for _, f := range m.Fields {
		out[f.Name] = f.Value
	}
	return out
}

func TestSSHLogin(t *testing.T) {
	tests := []struct {
		user string
		want notify.Severity
	}{
		{"alice", notify.SeverityInfo},
		{"root", notify.SeverityWarning},
	}
	for _, tt := range tests {
		t.Run(tt.user, func(t *testing.T) {
			h := newHarness(t, []journal.Entry{
				sshEntry("c1", "Accepted publickey for "+tt.user+" from 192.0.2.7 port 51234 ssh2: ED25519 "+testKeyFP),
			})
			h.run(t, func() bool { return len(h.store.Saved()) == 1 })

			msgs := h.notifier.Messages()
			if len(msgs) != 1 {
				t.Fatalf("got %d messages, want 1", len(msgs))
			}
			m := msgs[0]
			if m.Title != "SSH 로그인" || m.Severity != tt.want || !m.Time.Equal(t0) {
				t.Errorf("message = %+v", m)
			}
			want := map[string]string{
				"호스트":           "odyssey",
				"사용자":           tt.user,
				"접속 주소":         "192.0.2.7:51234",
				"인증 방식":         "publickey",
				"키 fingerprint": testKeyFP,
			}
			if got := fieldMap(m); !reflect.DeepEqual(got, want) {
				t.Errorf("fields = %v, want %v", got, want)
			}
			if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1"}) {
				t.Errorf("saved = %v", got)
			}
		})
	}
}

func TestSSHMessageKeyField(t *testing.T) {
	tests := []struct {
		name        string
		ev          sshlogin.Event
		wantField   bool
		wantValue   string
		wantLiteral bool
	}{
		{
			name:        "publickey with fingerprint",
			ev:          sshlogin.Event{User: "alice", Method: "publickey", KeyFingerprint: testKeyFP},
			wantField:   true,
			wantValue:   testKeyFP,
			wantLiteral: true,
		},
		{
			name:      "publickey without fingerprint",
			ev:        sshlogin.Event{User: "alice", Method: "publickey"},
			wantField: true,
			wantValue: "확인 불가",
		},
		{
			name: "password",
			ev:   sshlogin.Event{User: "alice", Method: "password"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got *notify.Field
			for _, f := range sshMessage(tt.ev).Fields {
				if f.Name == "키 fingerprint" {
					got = &f
				}
			}
			if (got != nil) != tt.wantField {
				t.Fatalf("key field present = %v, want %v", got != nil, tt.wantField)
			}
			if got == nil {
				return
			}
			if got.Value != tt.wantValue || got.Literal != tt.wantLiteral {
				t.Errorf("key field = %+v, want value %q literal %v", *got, tt.wantValue, tt.wantLiteral)
			}
		})
	}
}

func TestSSHUnknownHost(t *testing.T) {
	e := sshEntry("c1", "Accepted password for bob from 2001:db8::1 port 22 ssh2")
	e.Fields["_HOSTNAME"] = ""
	h := newHarness(t, []journal.Entry{e})
	h.run(t, func() bool { return len(h.notifier.Messages()) == 1 })
	got := fieldMap(h.notifier.Messages()[0])
	if got["호스트"] != "알 수 없음" || got["접속 주소"] != "[2001:db8::1]:22" {
		t.Errorf("fields = %v", got)
	}
}

func TestSpoofedSSHNotNotified(t *testing.T) {
	e := sshEntry("c1", "Accepted publickey for root from 192.0.2.7 port 1 ssh2")
	e.Fields["_UID"] = "1000"
	h := newHarness(t, []journal.Entry{e}, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return len(h.store.Saved()) == 1 })

	if n := len(h.notifier.Messages()); n != 0 {
		t.Errorf("got %d messages, want 0", n)
	}
	if logs := h.logs.String(); !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "possible spoofed sshd log") {
		t.Errorf("logs = %q", logs)
	}
}

func TestSecurityUpdateReport(t *testing.T) {
	entries := append(dnfRun("d"), dnfFinished("fin"))
	h := newHarness(t, entries)
	h.run(t, func() bool { return len(h.store.Saved()) > 0 })

	msgs := h.notifier.Messages()
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	m := msgs[0]
	if m.Title != "보안 업데이트 2개" || m.Severity != notify.SeverityWarning {
		t.Errorf("message = %+v", m)
	}
	const v = "6.12.0-264.25.1.el10_3"
	wantSections := []notify.Section{
		{Title: "Installing", Items: []notify.Item{{Name: "kernel", Value: v, Note: "x86_64"}}},
		{Title: "Upgrading", Items: []notify.Item{{Name: "kernel-tools", Value: v, Note: "x86_64"}}},
	}
	if !reflect.DeepEqual(m.Sections, wantSections) {
		t.Errorf("Sections = %+v, want %+v", m.Sections, wantSections)
	}
	if got := fieldMap(m); !reflect.DeepEqual(got, map[string]string{"호스트": "odyssey"}) {
		t.Errorf("fields = %v", got)
	}
}

func TestStartCursorSavedWithoutEntries(t *testing.T) {
	h := newHarness(t, nil, WithUnresumedJournal("start"))
	h.run(t, func() bool { return len(h.store.Saved()) > 0 })
	if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"start"}) {
		t.Errorf("saved = %q, want only the start of reading", got)
	}
}

func TestCursorHeldWhileRunBuffered(t *testing.T) {
	h := newHarness(t, dnfRun("d"), WithTickInterval(2*time.Millisecond))
	h.run(t, func() bool {
		// Wait until the entries have been consumed, then check that
		// nothing was saved or sent while the run is still buffered.
		h.src.mu.Lock()
		drained := len(h.src.entries) == 0
		h.src.mu.Unlock()
		if drained {
			time.Sleep(20 * time.Millisecond)
		}
		return drained
	})
	if got := h.store.Saved(); len(got) != 0 {
		t.Errorf("cursor saved while run buffered: %v", got)
	}
	if got := h.notifier.Messages(); len(got) != 0 {
		t.Errorf("notified before run finished: %v", got)
	}
}

func TestCursorSavedAfterIdleFlush(t *testing.T) {
	entries := dnfRun("d")
	h := newHarness(t, entries, WithTickInterval(2*time.Millisecond))
	last := entries[len(entries)-1].Cursor

	go func() {
		for len(h.store.Saved()) == 0 {
			h.src.mu.Lock()
			drained := len(h.src.entries) == 0
			h.src.mu.Unlock()
			if drained {
				time.Sleep(10 * time.Millisecond)
				h.setOffset(time.Hour)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	h.run(t, func() bool { return len(h.store.Saved()) > 0 })

	if got := h.store.Saved(); !reflect.DeepEqual(got, []string{last}) {
		t.Errorf("saved = %v, want [%s]", got, last)
	}
	if n := len(h.notifier.Messages()); n != 1 {
		t.Errorf("got %d messages, want 1", n)
	}
}

func TestUnparsableReportSendsRawLines(t *testing.T) {
	lines := []string{"The following updates are available on 'h':", "garbage"}
	var entries []journal.Entry
	for i, l := range lines {
		entries = append(entries, dnfEntry(fmt.Sprintf("d%d", i), l))
	}
	entries = append(entries, dnfFinished("fin"))
	h := newHarness(t, entries)
	h.run(t, func() bool { return len(h.notifier.Messages()) == 1 })

	m := h.notifier.Messages()[0]
	if m.Title != "보안 업데이트 알림: 형식 확인 필요" || m.Body != strings.Join(lines, "\n") || !m.Preformatted {
		t.Errorf("message = %+v", m)
	}
	if !strings.Contains(h.logs.String(), "level=WARN") {
		t.Errorf("no warning logged: %q", h.logs.String())
	}
}

func TestReportWithoutUpdatesNotNotified(t *testing.T) {
	entries := []journal.Entry{dnfEntry("d0", "No security updates needed, but 3 updates available"), dnfFinished("fin")}
	h := newHarness(t, entries, WithTickInterval(time.Millisecond))
	h.run(t, func() bool { return len(h.store.Saved()) > 0 })
	if n := len(h.notifier.Messages()); n != 0 {
		t.Errorf("got %d messages, want 0", n)
	}
}

func TestTruncatedField(t *testing.T) {
	col, err := secupdate.NewCollector(secupdate.Config{
		Units: []string{dnfUnit}, Comms: []string{"dnf-automatic"},
		IdleTimeout: time.Minute, MaxLines: len(rocky10Report) - 1, MaxBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, nil)
	h.agent.updates = col
	h.src.entries = append(dnfRun("d"), dnfFinished("fin"))
	h.run(t, func() bool { return h.notifier.Calls() > 0 || len(h.store.Saved()) > 0 })
	for _, m := range h.notifier.Messages() {
		if fieldMap(m)["잘림"] == "예" {
			return
		}
	}
	t.Errorf("no truncated field in %+v (logs: %s)", h.notifier.Messages(), h.logs.String())
}

func loginEntries() []journal.Entry {
	return []journal.Entry{sshEntry("c1", "Accepted publickey for alice from 192.0.2.7 port 1 ssh2")}
}

func TestRetryThenSuccess(t *testing.T) {
	h := newHarness(t, loginEntries())
	h.notifier.failures = []error{errors.New("boom"), errors.New("boom"), errors.New("boom")}
	h.run(t, func() bool { return len(h.store.Saved()) == 1 })

	if n := len(h.notifier.Messages()); n != 1 {
		t.Errorf("got %d messages, want 1", n)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	if got := h.sleeper.Delays(); !reflect.DeepEqual(got, want) {
		t.Errorf("delays = %v, want %v", got, want)
	}
}

func TestRejectedMessageGivesUp(t *testing.T) {
	h := newHarness(t, loginEntries())
	for range 10 {
		h.notifier.failures = append(h.notifier.failures, &discord.StatusError{StatusCode: 400})
	}
	h.run(t, func() bool { return len(h.store.Saved()) == 1 })

	if got := h.notifier.Calls(); got != 5 {
		t.Errorf("attempts = %d, want 5", got)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	if got := h.sleeper.Delays(); !reflect.DeepEqual(got, want) {
		t.Errorf("delays = %v, want %v", got, want)
	}
	if !strings.Contains(h.logs.String(), "level=ERROR") {
		t.Errorf("no error logged: %q", h.logs.String())
	}
}

func TestRateLimitHonored(t *testing.T) {
	h := newHarness(t, loginEntries())
	h.notifier.failures = []error{
		fmt.Errorf("notify: %w", &discord.RateLimitError{RetryAfter: 7 * time.Second}),
		&discord.RateLimitError{RetryAfter: 10 * time.Minute},
		&discord.RateLimitError{},
	}
	h.run(t, func() bool { return len(h.store.Saved()) == 1 })

	want := []time.Duration{7 * time.Second, time.Minute, 4 * time.Second}
	if got := h.sleeper.Delays(); !reflect.DeepEqual(got, want) {
		t.Errorf("delays = %v, want %v", got, want)
	}
}

func TestSaveFailureNotFatal(t *testing.T) {
	h := newHarness(t, loginEntries())
	h.store.err = errors.New("disk full")
	h.run(t, func() bool { return len(h.notifier.Messages()) == 1 && strings.Contains(h.logs.String(), "disk full") })
}

func TestSourceErrorReturned(t *testing.T) {
	h := newHarness(t, nil)
	sentinel := errors.New("journal gone")
	h.src.err = sentinel
	err := h.agent.Run(context.Background())
	if !errors.Is(err, sentinel) {
		t.Errorf("Run = %v, want %v", err, sentinel)
	}
}

func TestCancelReturnsNil(t *testing.T) {
	h := newHarness(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- h.agent.Run(ctx) }()
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
}

// noiseEntries returns n sshd entries that match no alert.
func noiseEntries(n int) []journal.Entry {
	var es []journal.Entry
	for i := range n {
		es = append(es, sshEntry(fmt.Sprintf("n%d", i), "Connection closed by 192.0.2.7 port 1 [preauth]"))
	}
	return es
}

func TestCursorOfSilentEntriesSavedOnTick(t *testing.T) {
	const n = 100
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, noiseEntries(n), WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		stop := h.start(t)
		synctest.Wait()
		if got := h.store.Saved(); len(got) != 0 {
			t.Errorf("saved %d cursors before the tick, want none", len(got))
		}

		time.Sleep(defaultTickInterval)
		synctest.Wait()
		if got, want := h.store.Saved(), []string{fmt.Sprintf("n%d", n-1)}; !reflect.DeepEqual(got, want) {
			t.Errorf("saved = %v, want %v", got, want)
		}

		time.Sleep(3 * defaultTickInterval)
		synctest.Wait()
		if got := h.store.Saved(); len(got) != 1 {
			t.Errorf("saved = %v, want no further saves while nothing changed", got)
		}
		if got := h.notifier.Messages(); len(got) != 0 {
			t.Errorf("messages = %+v, want none", got)
		}
		stop()
	})
}

func TestCursorSavedAtOnceAfterNotification(t *testing.T) {
	entries := slices.Concat(noiseEntries(3), loginEntries(), []journal.Entry{sshEntry("n9", "Connection closed by 192.0.2.7 port 1 [preauth]")})
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, entries, WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		stop := h.start(t)
		synctest.Wait()
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1"}) {
			t.Errorf("saved = %v, want [c1] and nothing for the silent entries around it", got)
		}

		time.Sleep(defaultTickInterval)
		synctest.Wait()
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1", "n9"}) {
			t.Errorf("saved = %v, want [c1 n9]", got)
		}
		stop()
	})
}

func TestCursorSavedAtOnceAfterDroppedNotification(t *testing.T) {
	entries := slices.Concat(noiseEntries(2), loginEntries())
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, entries, WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		h.agent.notifier = notifierFunc(func(context.Context, notify.Message) error {
			return &discord.StatusError{StatusCode: 400}
		})
		stop := h.start(t)
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1"}) {
			t.Errorf("saved = %v, want [c1]", got)
		}
		stop()
	})
}

func TestCursorSavedAtOnceAfterReportNotification(t *testing.T) {
	entries := slices.Concat(noiseEntries(2), dnfRun("d"), []journal.Entry{dnfFinished("fin")})
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, entries, WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		stop := h.start(t)
		synctest.Wait()
		if n := len(h.notifier.Messages()); n != 1 {
			t.Fatalf("got %d messages, want 1", n)
		}
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"fin"}) {
			t.Errorf("saved = %v, want [fin]", got)
		}
		stop()
	})
}

func TestCursorHeldWhenNotifiedWhileRunBuffered(t *testing.T) {
	run := dnfRun("d")
	entries := slices.Concat(run[:3], loginEntries(), run[3:])
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, entries, WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		stop := h.start(t)
		time.Sleep(3 * defaultTickInterval)
		synctest.Wait()
		if n := len(h.notifier.Messages()); n != 1 {
			t.Errorf("got %d messages, want only the login", n)
		}
		if got := h.store.Saved(); len(got) != 0 {
			t.Errorf("saved = %v while the run is buffered, want none", got)
		}
		stop()
	})
}

func TestSuppressedFailureSavedOnTick(t *testing.T) {
	entries := []journal.Entry{
		failureEntry("c1", "nginx.service", t0),
		failureEntry("c2", "nginx.service", t0.Add(time.Minute)),
		failureEntry("c3", "nginx.service", t0.Add(2*time.Minute)),
	}
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, entries, WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		stop := h.start(t)
		synctest.Wait()
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1"}) {
			t.Errorf("saved = %v, want [c1]: suppressed failures are not notifications", got)
		}

		time.Sleep(defaultTickInterval)
		synctest.Wait()
		if got := h.store.Saved(); !reflect.DeepEqual(got, []string{"c1", "c3"}) {
			t.Errorf("saved = %v, want [c1 c3]", got)
		}
		if n := len(h.notifier.Messages()); n != 1 {
			t.Errorf("got %d messages, want 1", n)
		}
		stop()
	})
}

func TestCancelSavesNoCursor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, noiseEntries(5), WithSleep(sleepContext), WithTickInterval(defaultTickInterval))
		stop := h.start(t)
		synctest.Wait()
		stop()
		if got := h.store.Saved(); len(got) != 0 {
			t.Errorf("saved = %v on shutdown, want none", got)
		}
	})
}

// Package agent wires the journal source, the event parsers and the notifier
// into the long-running watch loop.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/restic"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/state"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

const (
	defaultTickInterval = 5 * time.Second
	maxAttempts         = 5
	initialBackoff      = time.Second
	maxBackoff          = time.Minute

	// heartbeatInterval is the shortest time between heartbeat requests. It
	// matches the period of the check and stays well under the service's
	// limit of five requests per minute.
	heartbeatInterval = time.Minute
	// droppedFailureAfter is how many notifications in a row may be dropped
	// before a failure is signalled. A single rejected message is no sign
	// that the channel is broken.
	droppedFailureAfter = 3
	// droppedFailureDecay is how long after the last dropped notification the
	// failure signal stops. Dropped notifications only count while they are
	// recent, because on a host with few alerts no delivery may come to end
	// the signal for days, although the channel works.
	droppedFailureDecay = time.Hour
	// stalledAfter is how long delivery of one notification must keep failing
	// before a failure is signalled, so that a brief outage does not cause a
	// down and up alert pair.
	stalledAfter = time.Minute

	// reminderInterval is how long an unchanged update list stays silent. It
	// is half a day short of a week because the start of the daily dnf run is
	// randomized, and a run slightly early on day 7 must not slip to day 8.
	reminderInterval = 7*24*time.Hour - 12*time.Hour

	// unitFailureInterval is how long after a notified failure further
	// failures of the same unit stay silent.
	unitFailureInterval = 10 * time.Minute
)

// Source supplies journal entries in order.
type Source interface {
	// Next blocks until the next entry is available. It returns an error
	// wrapping ctx.Err() when ctx is done.
	Next(ctx context.Context) (journal.Entry, error)
	// CaughtUp returns a channel that is closed the first time Next has no
	// entry left to return and is about to wait for new ones.
	CaughtUp() <-chan struct{}
}

// CursorStore persists the journal position from which reading resumes after
// a restart.
type CursorStore interface {
	Save(cursor string) error
}

// NoticeStore persists the last delivered security update notice, so that an
// unchanged package list is not notified again after a restart.
type NoticeStore interface {
	LoadNotice() (state.Notice, error)
	SaveNotice(n state.Notice) error
}

// Option configures an Agent.
type Option func(*Agent)

// WithTickInterval sets how often finished dnf and restic runs are collected,
// and a missing backup is checked for, while no journal entries arrive. The
// default is 5 seconds.
func WithTickInterval(d time.Duration) Option {
	return func(a *Agent) { a.tickInterval = d }
}

// WithClock sets the function that supplies the current time.
func WithClock(now func() time.Time) Option {
	return func(a *Agent) { a.now = now }
}

// WithSleep sets the function used to wait between notification attempts. It
// must return early with ctx.Err() when ctx is done.
func WithSleep(sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(a *Agent) { a.sleep = sleep }
}

// Agent reads journal entries and sends a notification for each SSH login,
// each systemd unit failure, each finished security update report, each
// restic backup and each restic check that does not succeed. A unit that
// fails again within unitFailureInterval of its last notified failure is not
// notified again. A report that lists the same packages as the last delivered
// one is skipped until a weekly reminder is due. A missing restic backup is
// notified once per unit and period without a snapshot.
//
// Delivery is at-least-once. The cursor is saved only after an entry has been
// processed and no dnf or restic run is buffered, because a buffered run would
// be lost if the agent restarted from a later cursor. It is saved at once
// after an entry for which a notification was attempted, whether delivered or
// given up, so that a restart does not repeat it. After any other entry it is
// saved on the next tick, so that a flood of entries that need no notification
// does not cost a disk sync each. A restart then re-reads at most one tick of
// such entries; this repeats no notification, except that a unit failure
// suppressed within that time may be notified, because the suppression is not
// kept across restarts. While a run is buffered the cursor stays behind, so a
// restart re-reads entries that were already notified and may send duplicate
// notifications. A restic backup can stay buffered for as long as it runs, and
// for up to twice its maxRunTime if it never ends, even after it was reported
// as unfinished.
//
// A notification that cannot be delivered is retried until it succeeds or the
// agent stops, and holds back both the cursor and all later notifications.
// Only one that the notifier's endpoint keeps rejecting because of its content
// is dropped, so that it cannot block the journal forever.
type Agent struct {
	ssh          *sshlogin.Parser
	updates      *secupdate.Collector
	units        *unitfail.Parser
	source       Source
	store        CursorStore
	notices      NoticeStore
	notifier     notify.Notifier
	logger       *slog.Logger
	tickInterval time.Duration
	now          func() time.Time
	sleep        func(ctx context.Context, d time.Duration) error
	heartbeat    Heartbeat

	// backups and checks collect restic runs; nil turns the alert off.
	backups     *restic.Collector
	checks      *restic.Collector
	backupStore BackupStore
	staleAfter  time.Duration

	// lastBackups maps each backup unit to its newest restic backup, or to
	// when watching it began.
	lastBackups map[string]state.Backup

	// unresumed is set when reading did not resume from a saved cursor.
	unresumed bool

	// caughtUp is set once the source has reached the end of the journal.
	caughtUp bool

	// lastHeartbeat is the time of the last heartbeat attempt, whether it
	// succeeded or not.
	lastHeartbeat time.Time

	// dropped counts the notifications given up in a row, since the last
	// delivered one, and lastDropped is when the latest of them was given up.
	// The count expires droppedFailureDecay after lastDropped.
	dropped     int
	lastDropped time.Time

	// unsaved is the cursor of the latest processed entry, or of the entry
	// before the first one, that has not been saved yet.
	unsaved string

	// attempted is set by send. handle clears it before each entry, to tell
	// whether the entry caused a notification attempt.
	attempted bool

	// lastNotice is the last delivered update notice. It is kept in memory so
	// that a failing store does not bring back daily repeats.
	lastNotice state.Notice

	// failedUnits maps a unit to the journal time of its last notified
	// failure. It is kept only in memory.
	failedUnits map[string]time.Time
}

// New returns an Agent that reads from source and notifies through notifier.
// A nil ssh, updates or units turns off the matching alert.
func New(ssh *sshlogin.Parser, updates *secupdate.Collector, units *unitfail.Parser, source Source, store CursorStore, notices NoticeStore, notifier notify.Notifier, logger *slog.Logger, opts ...Option) *Agent {
	a := &Agent{
		ssh:          ssh,
		updates:      updates,
		units:        units,
		source:       source,
		store:        store,
		notices:      notices,
		notifier:     notifier,
		logger:       logger,
		tickInterval: defaultTickInterval,
		now:          time.Now,
		sleep:        sleepContext,
		failedUnits:  make(map[string]time.Time),
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

type nextResult struct {
	entry journal.Entry
	err   error
}

// Run processes journal entries until ctx is done, in which case it returns
// nil, or until the source fails, in which case it returns that error. It
// returns only after the goroutine reading the source has exited.
func (a *Agent) Run(ctx context.Context) error {
	a.loadNotice()
	a.loadBackups()
	// The records above must be measured from now before a saved cursor makes
	// the next start look resumed.
	a.saveCursor()

	ctx, cancel := context.WithCancel(ctx)
	results := make(chan nextResult)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.read(ctx, results)
	}()
	defer func() {
		cancel()
		<-done
	}()

	ticker := time.NewTicker(a.tickInterval)
	defer ticker.Stop()

	// The first ping waits a full interval, so that an agent that keeps failing
	// and being restarted does not look healthy.
	a.lastHeartbeat = a.now()

	caughtUp := a.source.CaughtUp()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-caughtUp:
			a.caughtUp, caughtUp = true, nil
		case r := <-results:
			if r.err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("agent: read journal: %w", r.err)
			}
			a.handle(ctx, r.entry)
		case <-ticker.C:
			a.flush(ctx)
			if ctx.Err() == nil {
				a.saveCursor()
			}
			a.checkStale(ctx)
			a.tickHeartbeat(ctx)
		}
	}
}

func (a *Agent) read(ctx context.Context, out chan<- nextResult) {
	for {
		e, err := a.source.Next(ctx)
		select {
		case out <- nextResult{entry: e, err: err}:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

// handle processes e. The cursor is saved at once only if a notification was
// attempted meanwhile, because replaying such an entry would notify it again.
func (a *Agent) handle(ctx context.Context, e journal.Entry) {
	a.attempted = false
	a.handleSSH(ctx, e)
	a.handleUnitFailure(ctx, e)
	a.addUpdate(e)
	a.addRestic(a.backups, e)
	a.addRestic(a.checks, e)
	a.flush(ctx)
	if ctx.Err() != nil {
		return
	}
	if e.Cursor != "" {
		a.unsaved = e.Cursor
	}
	if a.attempted {
		a.saveCursor()
	}
}

func (a *Agent) handleSSH(ctx context.Context, e journal.Entry) {
	if a.ssh == nil {
		return
	}
	ev, ok, err := a.ssh.Parse(e)
	switch {
	case errors.Is(err, sshlogin.ErrUntrustedSource):
		a.logger.Warn("possible spoofed sshd log", "err", err)
	case err != nil:
		a.logger.Warn("malformed sshd log", "err", err)
		a.send(ctx, rawSSHMessage(e))
	case ok:
		a.send(ctx, sshMessage(ev))
	}
}

func (a *Agent) handleUnitFailure(ctx context.Context, e journal.Entry) {
	if a.units == nil {
		return
	}
	ev, ok, err := a.units.Parse(e)
	switch {
	case errors.Is(err, unitfail.ErrUntrustedSource):
		a.logger.Warn("possible spoofed unit failure log", "err", err)
	case err != nil:
		a.logger.Warn("malformed unit failure log", "err", err)
		a.send(ctx, rawUnitFailureMessage(e))
	case ok:
		if last, suppressed := a.recentFailure(ev); suppressed {
			a.logger.Info("unit failure suppressed", "unit", ev.Unit, "result", ev.Result, "last_notified", last)
			return
		}
		a.send(ctx, unitFailureMessage(ev))
		a.recordFailure(ev)
	}
}

// recentFailure reports whether ev repeats a failure of the same unit that
// was notified less than unitFailureInterval earlier, and when that was. A
// last failure later than ev means the clock was set back; it is not trusted,
// because it could silence a unit indefinitely.
func (a *Agent) recentFailure(ev unitfail.Event) (last time.Time, suppressed bool) {
	last, ok := a.failedUnits[ev.Unit]
	if !ok {
		return time.Time{}, false
	}
	elapsed := ev.Time.Sub(last)
	return last, elapsed >= 0 && elapsed < unitFailureInterval
}

// recordFailure remembers the time of a notified failure. A message that
// could not be delivered is recorded too, because it would be rejected again.
// Records that no longer suppress anything as of ev are dropped, so memory
// grows only with the units that failed within unitFailureInterval.
func (a *Agent) recordFailure(ev unitfail.Event) {
	for unit, t := range a.failedUnits {
		if ev.Time.Sub(t) >= unitFailureInterval {
			delete(a.failedUnits, unit)
		}
	}
	a.failedUnits[ev.Unit] = ev.Time
}

// extendIdle counts d as blocked time of the enabled collectors.
func (a *Agent) extendIdle(d time.Duration) {
	if a.updates != nil {
		a.updates.ExtendIdle(d)
	}
	if a.backups != nil {
		a.backups.ExtendIdle(d)
	}
	if a.checks != nil {
		a.checks.ExtendIdle(d)
	}
}

func (a *Agent) addUpdate(e journal.Entry) {
	if a.updates == nil {
		return
	}
	_, err := a.updates.Add(e)
	switch {
	case errors.Is(err, secupdate.ErrUntrustedSource):
		a.logger.Warn("possible spoofed dnf-automatic log", "err", err)
	case err != nil:
		a.logger.Error("collect dnf-automatic output", "err", err)
	}
}

func (a *Agent) flush(ctx context.Context) {
	if a.updates != nil {
		for _, r := range a.updates.Ready(a.now()) {
			a.sendReport(ctx, r)
		}
	}
	a.flushRestic(ctx)
}

func (a *Agent) sendReport(ctx context.Context, r secupdate.Report) {
	pkgs, err := secupdate.ParsePackages(r.Lines)
	switch {
	case err != nil:
		a.logger.Warn("unrecognized dnf-automatic report", "err", err, "invocation", r.InvocationID)
		a.send(ctx, rawUpdateMessage(r))
	case len(pkgs) == 0:
		a.logger.Debug("dnf-automatic report without updates", "invocation", r.InvocationID)
		if a.lastNotice != (state.Notice{}) {
			a.recordNotice(state.Notice{})
		}
	default:
		a.sendUpdates(ctx, r, pkgs)
	}
}

// sendUpdates notifies pkgs unless the same list was delivered recently. Only
// a delivered list is recorded, so the next run repeats one that was dropped.
func (a *Agent) sendUpdates(ctx context.Context, r secupdate.Report, pkgs []secupdate.Package) {
	n := state.Notice{Fingerprint: secupdate.Fingerprint(pkgs), Time: r.End}
	if a.recentlyNotified(n) {
		a.logger.Info("security updates unchanged, notification skipped",
			"packages", len(pkgs), "last_notified", a.lastNotice.Time, "invocation", r.InvocationID)
		return
	}
	if a.send(ctx, updateMessage(r, pkgs)) {
		a.recordNotice(n)
	}
}

// recentlyNotified reports whether n repeats the last notice within
// reminderInterval. A last notice later than n means the clock was set back;
// it is not trusted, because it could silence alerts indefinitely.
func (a *Agent) recentlyNotified(n state.Notice) bool {
	elapsed := n.Time.Sub(a.lastNotice.Time)
	return n.Fingerprint == a.lastNotice.Fingerprint && elapsed >= 0 && elapsed < reminderInterval
}

// loadNotice restores the last notice. On failure the agent continues without
// one, at the cost of a repeated notification.
func (a *Agent) loadNotice() {
	n, err := a.notices.LoadNotice()
	if err != nil {
		a.logger.Warn("load last update notice, next report will be notified", "err", err)
		return
	}
	a.lastNotice = n
}

func (a *Agent) recordNotice(n state.Notice) {
	a.lastNotice = n
	if err := a.notices.SaveNotice(n); err != nil {
		a.logger.Error("save last update notice", "err", err)
	}
}

// saveCursor saves the unsaved cursor unless a run is buffered. Failures are
// logged because the agent can keep running; the cost is a replay after a
// restart. The unsaved cursor is retried on the next tick.
func (a *Agent) saveCursor() {
	if a.unsaved == "" || a.buffered() {
		return
	}
	if err := a.store.Save(a.unsaved); err != nil {
		a.logger.Error("save journal cursor", "err", err)
		return
	}
	a.unsaved = ""
}

// buffered reports whether any collector holds a run that has not ended.
func (a *Agent) buffered() bool {
	return (a.updates != nil && a.updates.Len() > 0) ||
		(a.backups != nil && a.backups.Len() > 0) ||
		(a.checks != nil && a.checks.Len() > 0)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

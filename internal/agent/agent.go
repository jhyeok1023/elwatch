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
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
)

const (
	defaultTickInterval = 5 * time.Second
	maxAttempts         = 5
	initialBackoff      = time.Second
	maxBackoff          = time.Minute
)

// Source supplies journal entries in order.
type Source interface {
	// Next blocks until the next entry is available. It returns an error
	// wrapping ctx.Err() when ctx is done.
	Next(ctx context.Context) (journal.Entry, error)
}

// CursorStore persists the journal position from which reading resumes after
// a restart.
type CursorStore interface {
	Save(cursor string) error
}

// Option configures an Agent.
type Option func(*Agent)

// WithTickInterval sets how often finished dnf runs are collected while no
// journal entries arrive. The default is 5 seconds.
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

// Agent reads journal entries and sends a notification for each SSH login
// and each finished security update report.
//
// Delivery is at-least-once. The cursor is saved only after an entry has been
// processed and no dnf run is buffered, because a buffered run would be lost
// if the agent restarted from a later cursor. While a run is buffered the
// cursor stays behind, so a restart re-reads entries that were already
// notified and may send duplicate notifications. Notifications that fail
// every attempt are dropped and do not hold the cursor back.
type Agent struct {
	ssh          *sshlogin.Parser
	updates      *secupdate.Collector
	source       Source
	store        CursorStore
	notifier     notify.Notifier
	logger       *slog.Logger
	tickInterval time.Duration
	now          func() time.Time
	sleep        func(ctx context.Context, d time.Duration) error

	// unsaved is the cursor of the latest processed entry that has not been
	// saved yet.
	unsaved string
}

// New returns an Agent that reads from source and notifies through notifier.
func New(ssh *sshlogin.Parser, updates *secupdate.Collector, source Source, store CursorStore, notifier notify.Notifier, logger *slog.Logger, opts ...Option) *Agent {
	a := &Agent{
		ssh:          ssh,
		updates:      updates,
		source:       source,
		store:        store,
		notifier:     notifier,
		logger:       logger,
		tickInterval: defaultTickInterval,
		now:          time.Now,
		sleep:        sleepContext,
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

	for {
		select {
		case <-ctx.Done():
			return nil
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

func (a *Agent) handle(ctx context.Context, e journal.Entry) {
	a.handleSSH(ctx, e)
	a.addUpdate(e)
	a.flush(ctx)
	if ctx.Err() != nil {
		return
	}
	if e.Cursor != "" {
		a.unsaved = e.Cursor
	}
	a.saveCursor()
}

func (a *Agent) handleSSH(ctx context.Context, e journal.Entry) {
	ev, ok, err := a.ssh.Parse(e)
	switch {
	case errors.Is(err, sshlogin.ErrUntrustedSource):
		a.logger.Warn("possible spoofed sshd log", "err", err)
	case err != nil:
		a.logger.Warn("malformed sshd log", "err", err)
	case ok:
		a.send(ctx, sshMessage(ev))
	}
}

func (a *Agent) addUpdate(e journal.Entry) {
	_, err := a.updates.Add(e)
	switch {
	case errors.Is(err, secupdate.ErrUntrustedSource):
		a.logger.Warn("possible spoofed dnf-automatic log", "err", err)
	case err != nil:
		a.logger.Error("collect dnf-automatic output", "err", err)
	}
}

func (a *Agent) flush(ctx context.Context) {
	for _, r := range a.updates.Ready(a.now()) {
		a.sendReport(ctx, r)
	}
}

func (a *Agent) sendReport(ctx context.Context, r secupdate.Report) {
	pkgs, err := secupdate.ParsePackages(r.Lines)
	switch {
	case err != nil:
		a.logger.Warn("unrecognized dnf-automatic report", "err", err, "invocation", r.InvocationID)
		a.send(ctx, rawUpdateMessage(r))
	case len(pkgs) == 0:
		a.logger.Debug("dnf-automatic report without updates", "invocation", r.InvocationID)
	default:
		a.send(ctx, updateMessage(r, pkgs))
	}
}

// saveCursor saves the unsaved cursor unless a dnf run is buffered. Failures are logged because the agent
// can keep running; the cost is a replay after a restart.
func (a *Agent) saveCursor() {
	if a.unsaved == "" || a.updates.Len() > 0 {
		return
	}
	if err := a.store.Save(a.unsaved); err != nil {
		a.logger.Error("save journal cursor", "err", err)
		return
	}
	a.unsaved = ""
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

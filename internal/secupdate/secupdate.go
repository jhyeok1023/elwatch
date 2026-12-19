// Package secupdate groups the output of dnf-automatic, as recorded in the
// systemd journal, into one report per service invocation.
//
// Callers drive a Collector with journal entries and call Ready after each
// entry and periodically to collect finished runs. ParsePackages extracts the
// package list from a report.
package secupdate

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

const (
	maxInvocations  = 16
	maxReleased     = 32
	invocationIDLen = 32
)

// ManagerScope is the unit of systemd's own log entries. A journal reader
// must include it to deliver the run completion messages Add looks for.
const ManagerScope = "init.scope"

const (
	outputTransport = "stdout"
	managerComm     = "systemd"
	// unitSuccessMessageID is systemd's catalog ID for "Deactivated
	// successfully", logged by PID 1 when a unit finishes without error.
	unitSuccessMessageID = "7ad2d189f7e94e70a38c781354912448"
)

// ErrUntrustedSource is returned by Collector.Add for an entry that claims a
// configured unit but fails journald's trusted-field checks.
var ErrUntrustedSource = errors.New("secupdate: untrusted journal entry")

// ErrTooManyInvocations is returned by Collector.Add when the entry would
// start a new invocation while the maximum number are already buffered and
// none of them has finished. The entry is dropped; callers should call Ready or
// Flush and may retry later.
var ErrTooManyInvocations = errors.New("secupdate: too many concurrent invocations")

// Config configures a Collector.
type Config struct {
	// Units lists the systemd unit names whose output is collected.
	Units []string

	// Comms lists the accepted _COMM values of the units' output.
	Comms []string

	// IdleTimeout is how long an invocation may go without a new entry before
	// Ready reports it as finished. It covers runs whose end systemd did not
	// report as a success, such as failures. It is measured on the collector's
	// clock from when entries are received, not from their journal timestamps.
	IdleTimeout time.Duration

	// EndGrace is how long Ready waits after a run's success message before
	// reporting it. journald receives service output and systemd's own
	// messages on separate sockets, so the last lines can be stored after
	// that message.
	EndGrace time.Duration

	// MaxLines is the maximum number of lines kept per invocation.
	MaxLines int

	// MaxBytes is the maximum total size of the lines kept per invocation.
	MaxBytes int
}

// DefaultConfig returns the default configuration.
func DefaultConfig() Config {
	return Config{
		Units:       []string{"dnf-automatic-notifyonly.service"},
		Comms:       []string{"dnf-automatic"},
		IdleTimeout: 30 * time.Second,
		EndGrace:    10 * time.Second,
		MaxLines:    500,
		MaxBytes:    64 << 10,
	}
}

// Report is the collected output of one service invocation.
//
// Lines are sanitized: control characters other than tab are replaced. Host
// is empty if the journal's _HOSTNAME is not a plain hostname.
type Report struct {
	InvocationID string
	Unit         string
	Host         string
	Lines        []string
	Start, End   time.Time
	Truncated    bool
}

// Collector groups journal entries by systemd invocation ID.
//
// A Collector is not safe for concurrent use.
type Collector struct {
	cfg   Config
	units map[string]bool
	runs  map[string]*run
	// released holds the IDs of recently reported finished runs, oldest first,
	// so that output stored after the report does not start a new run.
	released []string
	now      func() time.Time
}

type run struct {
	report   Report
	bytes    int
	lastSeen time.Time
	// endSeen is when the success message was received, or zero.
	endSeen time.Time
	// expedited reports that the finished run is due before its grace is
	// over, to make room for another one.
	expedited bool
}

// NewCollector returns a Collector for cfg, or an error if cfg is invalid.
func NewCollector(cfg Config) (*Collector, error) {
	if len(cfg.Units) == 0 {
		return nil, errors.New("secupdate: no units configured")
	}
	if len(cfg.Comms) == 0 {
		return nil, errors.New("secupdate: no comms configured")
	}
	if cfg.IdleTimeout <= 0 {
		return nil, fmt.Errorf("secupdate: idle timeout must be positive, got %v", cfg.IdleTimeout)
	}
	if cfg.EndGrace < 0 {
		return nil, fmt.Errorf("secupdate: end grace must not be negative, got %v", cfg.EndGrace)
	}
	if cfg.MaxLines <= 0 {
		return nil, fmt.Errorf("secupdate: max lines must be positive, got %d", cfg.MaxLines)
	}
	if cfg.MaxBytes <= 0 {
		return nil, fmt.Errorf("secupdate: max bytes must be positive, got %d", cfg.MaxBytes)
	}
	units := make(map[string]bool, len(cfg.Units))
	for _, u := range cfg.Units {
		if u == "" {
			return nil, errors.New("secupdate: empty unit name")
		}
		units[u] = true
	}
	cfg.Units = slices.Clone(cfg.Units)
	cfg.Comms = slices.Clone(cfg.Comms)
	return &Collector{
		cfg:   cfg,
		units: units,
		runs:  make(map[string]*run),
		now:   time.Now,
	}, nil
}

// Add offers a journal entry to the collector. It reports whether the entry
// was accepted into a report.
//
// Entries from units that are not configured, entries without a MESSAGE, and
// entries of a finished run that was already reported are ignored with
// (false, nil). An entry that names a configured unit but was
// not written to stdout by a root process with a configured _COMM, or lacks a
// well-formed invocation ID, yields an error wrapping ErrUntrustedSource.
//
// systemd's own message that a configured unit finished successfully is not a
// report line: Add returns (false, nil) and marks the run finished. Once an
// invocation reaches MaxLines or MaxBytes further lines are dropped and its
// report is marked Truncated; such entries are still accepted. An entry that
// would start a new invocation beyond the concurrency cap makes the oldest
// finished run due at once. If no run has finished, it yields
// ErrTooManyInvocations and is dropped.
func (c *Collector) Add(e journal.Entry) (bool, error) {
	unit := e.Fields["_SYSTEMD_UNIT"]
	if unit == ManagerScope {
		return false, c.markFinished(e)
	}
	if !c.units[unit] {
		return false, nil
	}
	if uid := e.Fields["_UID"]; uid != "0" {
		return false, fmt.Errorf("%w: unit %q from _UID %q", ErrUntrustedSource, unit, uid)
	}
	if tr := e.Fields["_TRANSPORT"]; tr != outputTransport {
		return false, fmt.Errorf("%w: unit %q via _TRANSPORT %q", ErrUntrustedSource, unit, tr)
	}
	if comm := e.Fields["_COMM"]; !slices.Contains(c.cfg.Comms, comm) {
		return false, fmt.Errorf("%w: unit %q from _COMM %q", ErrUntrustedSource, unit, comm)
	}
	id := e.Fields["_SYSTEMD_INVOCATION_ID"]
	if !validInvocationID(id) {
		return false, fmt.Errorf("%w: unit %q has invalid invocation ID", ErrUntrustedSource, unit)
	}
	msg, ok := e.Fields["MESSAGE"]
	if !ok || slices.Contains(c.released, id) {
		return false, nil
	}

	ru := c.runs[id]
	switch {
	case ru == nil:
		if len(c.runs) >= maxInvocations && !c.makeRoom() {
			return false, fmt.Errorf("%w: limit %d", ErrTooManyInvocations, maxInvocations)
		}
		ru = &run{report: Report{
			InvocationID: id,
			Unit:         unit,
			Host:         journal.ValidHost(e.Fields["_HOSTNAME"]),
			Start:        e.Realtime,
			End:          e.Realtime,
		}}
		c.runs[id] = ru
	case ru.report.Unit != unit:
		return false, fmt.Errorf("%w: invocation ID reused across units %q and %q", ErrUntrustedSource, ru.report.Unit, unit)
	}
	ru.lastSeen = c.now()

	r := &ru.report
	if e.Realtime.Before(r.Start) {
		r.Start = e.Realtime
	}
	if e.Realtime.After(r.End) {
		r.End = e.Realtime
	}

	line := journal.Sanitize(msg)
	if len(r.Lines) >= c.cfg.MaxLines || ru.bytes+len(line) > c.cfg.MaxBytes {
		r.Truncated = true
		return true, nil
	}
	r.Lines = append(r.Lines, line)
	ru.bytes += len(line)
	return true, nil
}

// makeRoom lets the next Ready report the finished run with the oldest output
// without waiting for the rest of its end grace. It reports false if no run
// has finished.
func (c *Collector) makeRoom() bool {
	var oldest *run
	for _, ru := range c.runs {
		if ru.endSeen.IsZero() || ru.expedited {
			continue
		}
		if oldest == nil || ru.report.End.Before(oldest.report.End) {
			oldest = ru
		}
	}
	if oldest == nil {
		return false
	}
	oldest.expedited = true
	return true
}

// markFinished handles an entry from the service manager and marks the run it
// reports on as successfully finished. PID 1 names that run in the UNIT and
// INVOCATION_ID fields.
func (c *Collector) markFinished(e journal.Entry) error {
	unit := e.Fields["UNIT"]
	if !c.units[unit] || e.Fields["MESSAGE_ID"] != unitSuccessMessageID {
		return nil
	}
	if e.Fields["_PID"] != "1" || e.Fields["_UID"] != "0" || e.Fields["_COMM"] != managerComm {
		return fmt.Errorf("%w: completion of unit %q not from PID 1", ErrUntrustedSource, unit)
	}
	if ru, ok := c.runs[e.Fields["INVOCATION_ID"]]; ok && ru.report.Unit == unit {
		ru.endSeen = c.now()
	}
	return nil
}

// Flush removes and returns the report for invocationID. The boolean is false
// if no such invocation is buffered.
func (c *Collector) Flush(invocationID string) (Report, bool) {
	ru, ok := c.runs[invocationID]
	if !ok {
		return Report{}, false
	}
	delete(c.runs, invocationID)
	return ru.report, true
}

// Ready removes and returns the reports that are due, ordered by Start and then
// InvocationID: runs whose success message was received at least EndGrace
// before now or that had to make room, and other runs whose last entry was
// received more than IdleTimeout before now. A report idle for exactly
// IdleTimeout is not yet ready.
//
// Receipt time is used rather than the journal timestamp because a reader
// catching up on an old journal would otherwise expire runs that are still
// being read.
func (c *Collector) Ready(now time.Time) []Report {
	var out []Report
	for id, ru := range c.runs {
		switch {
		case !ru.endSeen.IsZero():
			if ru.expedited || now.Sub(ru.endSeen) >= c.cfg.EndGrace {
				out = append(out, ru.report)
				c.release(id)
			}
		// An idle run may still be going, so its later output is not ignored.
		case now.Sub(ru.lastSeen) > c.cfg.IdleTimeout:
			out = append(out, ru.report)
			delete(c.runs, id)
		}
	}
	slices.SortFunc(out, func(a, b Report) int {
		if d := a.Start.Compare(b.Start); d != 0 {
			return d
		}
		return strings.Compare(a.InvocationID, b.InvocationID)
	})
	return out
}

// release forgets the run of id and remembers that it finished.
func (c *Collector) release(id string) {
	delete(c.runs, id)
	if len(c.released) == maxReleased {
		c.released = c.released[1:]
	}
	c.released = append(c.released, id)
}

// ExtendIdle postpones the idle expiry and the end grace of all buffered runs
// by d. Callers use it to exclude time during which they could not pass entries
// to Add.
func (c *Collector) ExtendIdle(d time.Duration) {
	for _, ru := range c.runs {
		ru.lastSeen = ru.lastSeen.Add(d)
		if !ru.endSeen.IsZero() {
			ru.endSeen = ru.endSeen.Add(d)
		}
	}
}

// validInvocationID reports whether id is 32 lowercase hexadecimal characters,
// the form systemd uses for invocation IDs.
func validInvocationID(id string) bool {
	if len(id) != invocationIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}

// Len returns the number of invocations currently buffered.
func (c *Collector) Len() int {
	return len(c.runs)
}

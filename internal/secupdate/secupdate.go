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
	"unicode"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

const maxInvocations = 16

const invocationIDLen = 32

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
// start a new invocation while the maximum number are already buffered. The
// entry is dropped; callers should call Ready or Flush and may retry later.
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
		MaxLines:    500,
		MaxBytes:    64 << 10,
	}
}

// Report is the collected output of one service invocation.
//
// Lines are sanitized: control characters other than tab are replaced.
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
	now   func() time.Time
}

type run struct {
	report   Report
	bytes    int
	lastSeen time.Time
	finished bool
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
// Entries from units that are not configured, and entries without a MESSAGE,
// are ignored with (false, nil). An entry that names a configured unit but was
// not written to stdout by a root process with a configured _COMM, or lacks a
// well-formed invocation ID, yields an error wrapping ErrUntrustedSource.
//
// systemd's own message that a configured unit finished successfully is not a
// report line: Add returns (false, nil) and marks the run ready. Once an invocation reaches MaxLines or MaxBytes
// further lines are dropped and its report is marked Truncated; such entries
// are still accepted. An entry that would start a new invocation beyond the
// concurrency cap yields ErrTooManyInvocations and is dropped.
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
	if !ok {
		return false, nil
	}

	ru := c.runs[id]
	switch {
	case ru == nil:
		if len(c.runs) >= maxInvocations {
			return false, fmt.Errorf("%w: limit %d", ErrTooManyInvocations, maxInvocations)
		}
		ru = &run{report: Report{
			InvocationID: id,
			Unit:         unit,
			Host:         sanitize(e.Fields["_HOSTNAME"]),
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

	line := sanitize(msg)
	if len(r.Lines) >= c.cfg.MaxLines || ru.bytes+len(line) > c.cfg.MaxBytes {
		r.Truncated = true
		return true, nil
	}
	r.Lines = append(r.Lines, line)
	ru.bytes += len(line)
	return true, nil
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
		ru.finished = true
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

// Ready removes and returns the reports of runs that systemd reported as
// finished, or whose last entry was received more than IdleTimeout before
// now, ordered by Start and then InvocationID. A report idle for exactly
// IdleTimeout is not yet ready.
//
// Receipt time is used rather than the journal timestamp because a reader
// catching up on an old journal would otherwise expire runs that are still
// being read.
func (c *Collector) Ready(now time.Time) []Report {
	var out []Report
	for id, ru := range c.runs {
		if ru.finished || now.Sub(ru.lastSeen) > c.cfg.IdleTimeout {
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

// sanitize replaces invalid UTF-8, control characters other than tab, and
// Unicode format characters (such as bidirectional overrides) with U+FFFD so
// that journal content cannot inject terminal or layout control into
// notifications.
func sanitize(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return '�'
		}
		return r
	}, s)
}

// Len returns the number of invocations currently buffered.
func (c *Collector) Len() int {
	return len(c.runs)
}

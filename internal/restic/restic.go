// Package restic groups the output of restic services, as recorded in the
// systemd journal, into one report per service invocation.
//
// A run ends when systemd logs that its unit finished, successfully or not.
// Unlike dnf-automatic, restic prints nothing while a backup is in progress
// unless it writes to a terminal, so silence does not mean that a run ended.
package restic

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

// ManagerScope is the unit of systemd's own log entries. A journal reader
// must include it to deliver the messages that end a run.
const ManagerScope = "init.scope"

// ResultSuccess is the Report.Result of a run whose unit finished without
// error. Other results are systemd's UNIT_RESULT values, such as "exit-code".
const ResultSuccess = "success"

const (
	maxInvocations  = 16
	invocationIDLen = 32
	maxResultLen    = 32
	outputTransport = "stdout"
	managerComm     = "systemd"

	// successMessageID is systemd's catalog ID for "Deactivated successfully",
	// and failureMessageID the one for "Failed with result".
	successMessageID = "7ad2d189f7e94e70a38c781354912448"
	failureMessageID = "d9b373ed55a64feb8242e02dbe79a49c"
)

// ErrUntrustedSource is returned by Collector.Add for an entry that claims a
// configured unit but fails journald's trusted-field checks.
var ErrUntrustedSource = errors.New("restic: untrusted journal entry")

// ErrTooManyInvocations is returned by Collector.Add when the entry would
// start a new invocation while the maximum number are already buffered. The
// entry is dropped.
var ErrTooManyInvocations = errors.New("restic: too many concurrent invocations")

// Config configures a Collector.
type Config struct {
	// Units lists the systemd unit names whose output is collected.
	Units []string

	// Comms lists the accepted _COMM values of restic's output. Output of
	// other processes of the units, such as ExecStartPre commands, is ignored.
	Comms []string

	// MaxIdle is how long a run may go without a new entry before Ready
	// reports it with an empty Result. It only covers runs whose end the
	// journal never shows, so it must exceed the longest silent backup. It is
	// measured on the collector's clock from when entries are received.
	MaxIdle time.Duration

	// MaxIssues is the maximum number of issue lines kept per invocation.
	MaxIssues int
}

// DefaultBackupConfig returns the default configuration for backup units.
func DefaultBackupConfig() Config {
	return Config{
		Units:     []string{"restic-backup.service"},
		Comms:     []string{"restic"},
		MaxIdle:   24 * time.Hour,
		MaxIssues: 20,
	}
}

// DefaultCheckConfig returns the default configuration for check units. It
// lists no units, because no check unit name is known to be common.
func DefaultCheckConfig() Config {
	cfg := DefaultBackupConfig()
	cfg.Units = nil
	return cfg
}

// Report is the outcome of one service invocation.
//
// Issues holds the output lines that are neither part of the backup summary
// nor known progress messages, such as errors and warnings. They are
// sanitized: control characters other than tab are replaced.
type Report struct {
	InvocationID string
	Unit         string
	Host         string
	// Result is ResultSuccess, a systemd UNIT_RESULT value, or empty if the
	// run expired without a recorded end.
	Result string
	// HasOutput reports whether restic logged anything during the run. A run
	// without output failed before restic started.
	HasOutput     bool
	Summary       Summary
	Issues        []string
	OmittedIssues int
	Start, End    time.Time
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
	lastSeen time.Time
	finished bool
}

// NewCollector returns a Collector for cfg, or an error if cfg is invalid.
func NewCollector(cfg Config) (*Collector, error) {
	if len(cfg.Units) == 0 {
		return nil, errors.New("restic: no units configured")
	}
	if len(cfg.Comms) == 0 {
		return nil, errors.New("restic: no comms configured")
	}
	if cfg.MaxIdle <= 0 {
		return nil, fmt.Errorf("restic: max idle must be positive, got %v", cfg.MaxIdle)
	}
	if cfg.MaxIssues <= 0 {
		return nil, fmt.Errorf("restic: max issues must be positive, got %d", cfg.MaxIssues)
	}
	units := make(map[string]bool, len(cfg.Units))
	for _, u := range cfg.Units {
		if u == "" {
			return nil, errors.New("restic: empty unit name")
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
// Entries from units that are not configured, entries from other processes of
// a configured unit, and entries without a MESSAGE are ignored with
// (false, nil). An entry from a configured comm that was not written to stdout
// by a root process, or lacks a well-formed invocation ID, yields an error
// wrapping ErrUntrustedSource.
//
// systemd's own message that a configured unit finished is not a report line:
// Add returns (false, nil) and marks the run ready, creating an empty report
// if no output was seen. An entry that would start a new invocation beyond the
// concurrency cap yields ErrTooManyInvocations and is dropped.
func (c *Collector) Add(e journal.Entry) (bool, error) {
	unit := e.Fields["_SYSTEMD_UNIT"]
	if unit == ManagerScope {
		return false, c.markFinished(e)
	}
	if !c.units[unit] || !slices.Contains(c.cfg.Comms, e.Fields["_COMM"]) {
		return false, nil
	}
	if uid := e.Fields["_UID"]; uid != "0" {
		return false, fmt.Errorf("%w: unit %q from _UID %q", ErrUntrustedSource, unit, uid)
	}
	if tr := e.Fields["_TRANSPORT"]; tr != outputTransport {
		return false, fmt.Errorf("%w: unit %q via _TRANSPORT %q", ErrUntrustedSource, unit, tr)
	}
	id := e.Fields["_SYSTEMD_INVOCATION_ID"]
	if !validInvocationID(id) {
		return false, fmt.Errorf("%w: unit %q has invalid invocation ID", ErrUntrustedSource, unit)
	}
	msg, ok := e.Fields["MESSAGE"]
	if !ok {
		return false, nil
	}

	ru, err := c.lookup(id, unit, e)
	if err != nil {
		return false, err
	}
	ru.lastSeen = c.now()
	r := &ru.report
	r.HasOutput = true
	c.addLine(r, journal.Sanitize(msg))
	return true, nil
}

// lookup returns the buffered run of id, starting one at e if there is none.
func (c *Collector) lookup(id, unit string, e journal.Entry) (*run, error) {
	ru := c.runs[id]
	switch {
	case ru == nil:
		if len(c.runs) >= maxInvocations {
			return nil, fmt.Errorf("%w: limit %d", ErrTooManyInvocations, maxInvocations)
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
		return nil, fmt.Errorf("%w: invocation ID reused across units %q and %q", ErrUntrustedSource, ru.report.Unit, unit)
	}
	r := &ru.report
	if e.Realtime.Before(r.Start) {
		r.Start = e.Realtime
	}
	if e.Realtime.After(r.End) {
		r.End = e.Realtime
	}
	return ru, nil
}

func (c *Collector) addLine(r *Report, line string) {
	if r.Summary.parseLine(line) || isProgress(line) {
		return
	}
	if len(r.Issues) >= c.cfg.MaxIssues {
		r.OmittedIssues++
		return
	}
	r.Issues = append(r.Issues, line)
}

// markFinished handles an entry from the service manager and records the
// result of the run it reports on. PID 1 names that run in the UNIT and
// INVOCATION_ID fields.
func (c *Collector) markFinished(e journal.Entry) error {
	unit := e.Fields["UNIT"]
	if !c.units[unit] {
		return nil
	}
	var result string
	switch e.Fields["MESSAGE_ID"] {
	case successMessageID:
		result = ResultSuccess
	case failureMessageID:
		result = e.Fields["UNIT_RESULT"]
	default:
		return nil
	}
	if e.Fields["_PID"] != "1" || e.Fields["_UID"] != "0" || e.Fields["_COMM"] != managerComm {
		return fmt.Errorf("%w: end of unit %q not from PID 1", ErrUntrustedSource, unit)
	}
	if !validResult(result) {
		return fmt.Errorf("%w: end of unit %q has an invalid result", ErrUntrustedSource, unit)
	}
	id := e.Fields["INVOCATION_ID"]
	if !validInvocationID(id) {
		return fmt.Errorf("%w: end of unit %q has an invalid invocation ID", ErrUntrustedSource, unit)
	}
	ru, err := c.lookup(id, unit, e)
	if err != nil {
		return err
	}
	ru.lastSeen = c.now()
	ru.finished = true
	ru.report.Result = result
	return nil
}

// Ready removes and returns the reports of runs that systemd reported as
// finished, or whose last entry was received more than MaxIdle before now,
// ordered by Start and then InvocationID.
func (c *Collector) Ready(now time.Time) []Report {
	var out []Report
	for id, ru := range c.runs {
		if ru.finished || now.Sub(ru.lastSeen) > c.cfg.MaxIdle {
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

// ExtendIdle postpones the idle expiry of all buffered runs by d. Callers use
// it to exclude time during which they could not pass entries to Add.
func (c *Collector) ExtendIdle(d time.Duration) {
	for _, ru := range c.runs {
		ru.lastSeen = ru.lastSeen.Add(d)
	}
}

// Len returns the number of invocations currently buffered.
func (c *Collector) Len() int {
	return len(c.runs)
}

// validInvocationID reports whether id is 32 lowercase hexadecimal characters,
// the form systemd uses for invocation IDs.
func validInvocationID(id string) bool {
	return len(id) == invocationIDLen && isLowerHex(id)
}

func validResult(s string) bool {
	if len(s) == 0 || len(s) > maxResultLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && c != '-' {
			return false
		}
	}
	return true
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if b := s[i]; (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}

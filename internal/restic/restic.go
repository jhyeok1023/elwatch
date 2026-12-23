// Package restic groups the output of restic services, as recorded in the
// systemd journal, into one report per service invocation.
//
// A run ends when systemd logs that its unit finished, successfully or not, or
// when the host boots again before that. Unlike dnf-automatic, restic prints
// nothing while a backup is in progress unless it writes to a terminal, so
// silence does not mean that a run ended.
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
	maxReleased     = 32
	maxAbandoned    = 32
	invocationIDLen = 32
	maxResultLen    = 32
	outputTransport = "stdout"
	managerComm     = "systemd"
	maxTailIssues   = 5

	// successMessageID is systemd's catalog ID for "Deactivated successfully",
	// and failureMessageID the one for "Failed with result".
	successMessageID = "7ad2d189f7e94e70a38c781354912448"
	failureMessageID = "d9b373ed55a64feb8242e02dbe79a49c"
)

// ErrUntrustedSource is returned by Collector.Add for an entry that claims a
// configured unit but fails journald's trusted-field checks.
var ErrUntrustedSource = errors.New("restic: untrusted journal entry")

// ErrTooManyInvocations is returned by Collector.Add when the entry would
// start a new invocation while the maximum number are already buffered and
// none of them has ended. The entry is dropped.
var ErrTooManyInvocations = errors.New("restic: too many concurrent invocations")

// Config configures a Collector.
type Config struct {
	// Units lists the systemd unit names whose output is collected.
	Units []string

	// Comms lists the accepted _COMM values of restic's output. Output of
	// other processes of the units, such as ExecStartPre commands, is ignored.
	Comms []string

	// MaxRunTime is how long after its first entry a run may go without an
	// end before Ready reports it as unfinished. It is the longer of the time
	// on the collector's clock since the first entry was received and the
	// journal time between the first entry and the newest entry offered to
	// Add, so that a restart that reads the run again does not reset it.
	MaxRunTime time.Duration

	// EndGrace is how long Ready waits after a run's end before reporting it.
	// journald receives service output and systemd's own messages on separate
	// sockets, so restic's last lines can be stored after the end message.
	EndGrace time.Duration

	// MaxIssues is the maximum number of issue lines kept per invocation.
	MaxIssues int
}

// DefaultBackupConfig returns the default configuration for backup units.
func DefaultBackupConfig() Config {
	return Config{
		Units:      []string{"restic-backup.service"},
		Comms:      []string{"restic"},
		MaxRunTime: 48 * time.Hour,
		EndGrace:   10 * time.Second,
		MaxIssues:  20,
	}
}

// DefaultCheckConfig returns the default configuration for check units. It
// lists no units, because no check unit name is known to be common.
func DefaultCheckConfig() Config {
	cfg := DefaultBackupConfig()
	cfg.Units = nil
	return cfg
}

// Report is the state of one service invocation.
//
// Issues holds the output lines that are neither part of the backup summary
// nor known progress messages, such as errors and warnings. They are
// sanitized: control characters other than tab are replaced. When there are
// more than MaxIssues, Issues holds the first ones and TailIssues the last
// few, so that restic's final error survives; OmittedIssues counts the lines
// between them.
type Report struct {
	InvocationID string
	Unit         string
	Host         string
	// Result is ResultSuccess or a systemd UNIT_RESULT value. It is empty
	// for a run that exceeded MaxRunTime; such a run is reported again with
	// its result when it ends. It is also empty for an interrupted run.
	Result string
	// Interrupted reports that the host booted again before the run ended,
	// so systemd never logged its end.
	Interrupted bool
	// HasOutput reports whether restic logged anything during the run, even
	// if that output has been dropped since. A run first seen through its
	// end, such as one that failed before restic started, has none.
	HasOutput     bool
	Summary       Summary
	Issues        []string
	OmittedIssues int
	TailIssues    []string
	Start, End    time.Time
}

// Collector groups journal entries by systemd invocation ID.
//
// A Collector is not safe for concurrent use.
type Collector struct {
	cfg   Config
	units map[string]bool
	runs  map[string]*run
	// released holds the IDs of recently reported runs, oldest first, so that
	// output stored after the report does not start a new run.
	released []string
	// abandoned holds the IDs of recent runs whose buffered output Ready
	// dropped, oldest first, so that their end is still reported.
	abandoned []string
	// latest is the newest Realtime of the entries offered to Add.
	latest time.Time
	now    func() time.Time
}

type run struct {
	report Report
	// boot is the _BOOT_ID of the run's first entry.
	boot string
	// firstSeen is when the first entry of the run was received.
	firstSeen time.Time
	// endSeen is when the end of the run was received, or zero.
	endSeen time.Time
	// expedited reports that the ended run is due before its grace is over,
	// to make room for another one.
	expedited bool
	// overdue reports that the run was reported as unfinished.
	overdue bool
	// revived reports that output arrived after the overdue report.
	revived bool
	// snapshotPID is the _PID of the process that printed the snapshot line
	// of the report, or empty if there is none.
	snapshotPID string
}

// NewCollector returns a Collector for cfg, or an error if cfg is invalid.
func NewCollector(cfg Config) (*Collector, error) {
	if len(cfg.Units) == 0 {
		return nil, errors.New("restic: no units configured")
	}
	if len(cfg.Comms) == 0 {
		return nil, errors.New("restic: no comms configured")
	}
	if cfg.MaxRunTime <= 0 {
		return nil, fmt.Errorf("restic: max run time must be positive, got %v", cfg.MaxRunTime)
	}
	if cfg.EndGrace < 0 {
		return nil, fmt.Errorf("restic: end grace must not be negative, got %v", cfg.EndGrace)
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
// a configured unit, entries without a MESSAGE and entries of a run that was
// already reported as ended are ignored with (false, nil). Every entry still
// advances the collector's journal time, and one from another boot ends the
// buffered runs of earlier boots as interrupted. An entry from a
// configured comm that was not written to stdout by a root process, or lacks
// a well-formed invocation ID, yields an error wrapping ErrUntrustedSource.
//
// systemd's own message that a configured unit finished is not a report line:
// Add returns (false, nil) and records the run's result, creating an empty
// report if no output was seen. An entry that would start a new invocation
// beyond the concurrency cap makes the oldest ended run due at once. If no run
// has ended, it yields ErrTooManyInvocations and is dropped. Callers that read
// a backlog must therefore call Ready after each entry.
func (c *Collector) Add(e journal.Entry) (bool, error) {
	c.observe(e)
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
	if !ok || slices.Contains(c.released, id) {
		return false, nil
	}

	ru, err := c.lookup(id, unit, e)
	if err != nil {
		return false, err
	}
	r := &ru.report
	r.HasOutput = true
	if ru.overdue {
		ru.revived = true
	}
	c.addLine(ru, e.Fields["_PID"], journal.Sanitize(msg))
	return true, nil
}

// observe advances the journal time to e and marks the unfinished runs of an
// earlier boot as interrupted: systemd can no longer log their end.
func (c *Collector) observe(e journal.Entry) {
	if e.Realtime.After(c.latest) {
		c.latest = e.Realtime
	}
	boot := e.Fields["_BOOT_ID"]
	if boot == "" {
		return
	}
	for _, ru := range c.runs {
		if ru.endSeen.IsZero() && ru.boot != "" && ru.boot != boot && e.Realtime.After(ru.report.End) {
			ru.report.Interrupted = true
			ru.endSeen = c.now()
		}
	}
}

// lookup returns the buffered run of id, starting one at e if there is none.
func (c *Collector) lookup(id, unit string, e journal.Entry) (*run, error) {
	ru := c.runs[id]
	switch {
	case ru == nil:
		if len(c.runs) >= maxInvocations && !c.makeRoom() {
			return nil, fmt.Errorf("%w: limit %d", ErrTooManyInvocations, maxInvocations)
		}
		// An abandoned run had output and was reported as unfinished.
		abandoned := slices.Contains(c.abandoned, id)
		ru = &run{
			report: Report{
				InvocationID: id,
				Unit:         unit,
				Host:         journal.ValidHost(e.Fields["_HOSTNAME"]),
				HasOutput:    abandoned,
				Start:        e.Realtime,
				End:          e.Realtime,
			},
			boot:      e.Fields["_BOOT_ID"],
			firstSeen: c.now(),
			overdue:   abandoned,
		}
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

// makeRoom lets the next Ready report the ended run with the oldest output
// without waiting for the rest of its end grace. It reports false if no run
// has ended.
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

// addLine records line, printed by the process pid, in the report of ru.
//
// restic prints nothing after the snapshot line except the incomplete
// warning, and exits. Any other later line from the same process means that
// the snapshot line was not restic's own report: it can be text that restic
// quoted, such as a file name with a newline in an error message. Lines from
// other processes of the unit cannot say anything about it.
func (c *Collector) addLine(ru *run, pid, line string) {
	r := &ru.report
	if r.Summary.Snapshot != "" && pid == ru.snapshotPID && line != incompleteLine && !isProgress(line) {
		r.Summary.Snapshot = ""
	}
	if r.Summary.parseLine(line) {
		if snapshotRE.MatchString(line) {
			ru.snapshotPID = pid
		}
		return
	}
	if isProgress(line) {
		return
	}
	switch {
	case len(r.Issues) < c.cfg.MaxIssues:
		r.Issues = append(r.Issues, line)
	case len(r.TailIssues) < maxTailIssues:
		r.TailIssues = append(r.TailIssues, line)
	default:
		// The report may have been copied out already, so its slice is not
		// shifted in place.
		r.TailIssues = append(slices.Clone(r.TailIssues[1:]), line)
		r.OmittedIssues++
	}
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
	if slices.Contains(c.released, id) {
		return nil
	}
	ru, err := c.lookup(id, unit, e)
	if err != nil {
		return err
	}
	ru.endSeen = c.now()
	ru.report.Result = result
	return nil
}

// Ready returns the reports that are due, ordered by Start and then
// InvocationID: runs whose end, or interruption, was received at least
// EndGrace before now or that had to make room, which are removed, and runs that exceeded MaxRunTime
// without an end, which are reported once as unfinished and kept so that
// their end is still reported. The output of an unfinished run is dropped
// without a report once it exceeds twice MaxRunTime. Later entries of that run
// are collected again, so its end is reported with the output that followed.
func (c *Collector) Ready(now time.Time) []Report {
	var out []Report
	for id, ru := range c.runs {
		age := c.age(ru, now)
		switch {
		case !ru.endSeen.IsZero():
			if ru.expedited || now.Sub(ru.endSeen) >= c.cfg.EndGrace {
				out = append(out, ru.report)
				c.release(id)
			}
		// Subtracting instead of doubling MaxRunTime cannot overflow.
		case age-c.cfg.MaxRunTime > c.cfg.MaxRunTime:
			c.abandon(id)
		case !ru.overdue && age > c.cfg.MaxRunTime:
			ru.overdue = true
			out = append(out, ru.report)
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

// age returns how long ru has run as of now. See Config.MaxRunTime.
func (c *Collector) age(ru *run, now time.Time) time.Duration {
	return max(now.Sub(ru.firstSeen), c.latest.Sub(ru.report.Start))
}

// release forgets the run of id and remembers that it ended.
func (c *Collector) release(id string) {
	delete(c.runs, id)
	if len(c.released) == maxReleased {
		c.released = c.released[1:]
	}
	c.released = append(c.released, id)
}

// abandon drops the buffered output of the run of id and remembers that the
// run has not ended.
func (c *Collector) abandon(id string) {
	delete(c.runs, id)
	if slices.Contains(c.abandoned, id) {
		return
	}
	if len(c.abandoned) == maxAbandoned {
		c.abandoned = c.abandoned[1:]
	}
	c.abandoned = append(c.abandoned, id)
}

// Units returns the systemd unit names whose output is collected.
func (c *Collector) Units() []string { return slices.Clone(c.cfg.Units) }

// ExtendIdle postpones the expiry and the end grace of all buffered runs by
// d. Callers use it to exclude time during which they could not pass entries
// to Add.
func (c *Collector) ExtendIdle(d time.Duration) {
	for _, ru := range c.runs {
		ru.firstSeen = ru.firstSeen.Add(d)
		if !ru.endSeen.IsZero() {
			ru.endSeen = ru.endSeen.Add(d)
		}
	}
}

// Ending reports whether a run of unit has ended and waits for its end grace, so
// that Ready is about to report it.
func (c *Collector) Ending(unit string) bool {
	for _, ru := range c.runs {
		if ru.report.Unit == unit && !ru.endSeen.IsZero() {
			return true
		}
	}
	return false
}

// Len returns the number of buffered runs whose report is still pending. A
// run already reported as unfinished is not counted, so that it does not
// hold back the caller's journal position indefinitely, unless it received
// output after that report: its summary may still be in flight.
func (c *Collector) Len() int {
	n := 0
	for _, ru := range c.runs {
		if !ru.overdue || ru.revived || !ru.endSeen.IsZero() {
			n++
		}
	}
	return n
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

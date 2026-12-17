// Package unitfail parses systemd unit failure events from the journal
// entries that PID 1 writes when a unit fails.
package unitfail

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

// ErrUntrustedSource indicates that an entry carrying the unit failure
// message ID was not emitted by the systemd manager, which may be a spoofing
// attempt.
var ErrUntrustedSource = errors.New("unitfail: untrusted source")

// ErrMalformed indicates that a trusted unit failure entry did not pass
// validation.
var ErrMalformed = errors.New("unitfail: malformed unit failure entry")

// failureMessageID is the MESSAGE_ID that systemd's unit_log_failure attaches
// to every unit failure it logs.
const failureMessageID = "d9b373ed55a64feb8242e02dbe79a49c"

const (
	maxUnitNameLen = 255
	maxResultLen   = 32
)

var unitSuffixes = []string{
	".service", ".socket", ".target", ".device", ".mount",
	".automount", ".swap", ".timer", ".path", ".slice", ".scope",
}

// Event is a unit failure.
//
// Host is the journal's _HOSTNAME, or empty if it is not a plain hostname.
type Event struct {
	Unit   string
	Result string
	Host   string
	Time   time.Time
}

// Config configures failure notifications.
type Config struct {
	// Ignore lists unit names whose failures are never reported. Names are
	// matched exactly, so each instance of a template unit must be listed.
	Ignore []string
}

// DefaultConfig returns a Config that reports every unit.
func DefaultConfig() Config {
	return Config{}
}

// Parser extracts unit failure events from journal entries.
type Parser struct {
	ignore []string
}

// NewParser returns a Parser that applies cfg.
func NewParser(cfg Config) *Parser {
	return &Parser{ignore: slices.Clone(cfg.Ignore)}
}

// Parse converts a journal entry into a failure Event. It reports ok=false
// without an error for entries that are not unit failures and for ignored
// units. An entry with the failure message ID from an untrusted source yields
// an error wrapping ErrUntrustedSource; a trusted one that fails validation
// yields an error wrapping ErrMalformed.
func (p *Parser) Parse(e journal.Entry) (Event, bool, error) {
	if e.Fields["MESSAGE_ID"] != failureMessageID {
		return Event{}, false, nil
	}
	if err := checkSource(e); err != nil {
		return Event{}, false, err
	}

	unit := e.Fields["UNIT"]
	if err := CheckUnitName(unit); err != nil {
		return Event{}, false, fmt.Errorf("%w: unit %q: %w", ErrMalformed, unit, err)
	}
	result := e.Fields["UNIT_RESULT"]
	if !validResult(result) {
		return Event{}, false, fmt.Errorf("%w: invalid result %q", ErrMalformed, result)
	}
	if slices.Contains(p.ignore, unit) {
		return Event{}, false, nil
	}

	return Event{
		Unit:   unit,
		Result: result,
		Host:   journal.ValidHost(e.Fields["_HOSTNAME"]),
		Time:   e.Realtime,
	}, true, nil
}

// CheckUnitName reports why name is not a valid systemd unit name. The error
// omits name because a secret may have been set in its place.
func CheckUnitName(name string) error {
	if len(name) == 0 || len(name) > maxUnitNameLen {
		return fmt.Errorf("unit name length %d is out of range", len(name))
	}
	for i := 0; i < len(name); i++ {
		if !validUnitByte(name[i]) {
			return errors.New("unit name contains an invalid character")
		}
	}
	i := slices.IndexFunc(unitSuffixes, func(s string) bool { return strings.HasSuffix(name, s) })
	if i < 0 {
		return errors.New("unit name has an unknown type suffix")
	}
	base := strings.TrimSuffix(name, unitSuffixes[i])
	if base == "" || base[0] == '@' || strings.Count(base, "@") > 1 {
		return errors.New("unit name has an invalid prefix")
	}
	// A template name never appears in a failure entry, so ignoring one would
	// silently match nothing.
	if strings.HasSuffix(base, "@") {
		return errors.New("unit name is a template without an instance")
	}
	return nil
}

func validUnitByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte(`:_.\@-`, c) >= 0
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

// checkSource accepts only entries written by the system manager itself.
// The underscore-prefixed fields are set by journald and cannot be forged by
// the logging process.
func checkSource(e journal.Entry) error {
	pid := e.Fields["_PID"]
	uid := e.Fields["_UID"]
	comm := e.Fields["_COMM"]
	unit := e.Fields["_SYSTEMD_UNIT"]
	transport := e.Fields["_TRANSPORT"]
	if pid == "1" && uid == "0" && comm == "systemd" && unit == "init.scope" && transport == "journal" {
		return nil
	}
	return fmt.Errorf("%w: pid=%q uid=%q comm=%q unit=%q transport=%q",
		ErrUntrustedSource, pid, uid, comm, unit, transport)
}

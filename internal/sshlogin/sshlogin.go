// Package sshlogin parses successful SSH login events from sshd journal
// entries.
package sshlogin

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

// ErrUntrustedSource indicates that an entry resembling a successful login
// was not emitted by the expected sshd process, which may be a spoofing
// attempt.
var ErrUntrustedSource = errors.New("sshlogin: untrusted source")

// ErrMalformed indicates that a trusted entry looked like a successful login
// but did not match the expected format.
var ErrMalformed = errors.New("sshlogin: malformed login message")

const acceptedPrefix = "Accepted "

// acceptedRE is anchored at both ends and uses \S+ for every field so that
// a crafted message cannot shift field boundaries.
var acceptedRE = regexp.MustCompile(
	`\AAccepted (\S+) for (\S+) from (\S+) port ([0-9]{1,5}) ssh2(?:: [^\n]*)?\z`)

var userRE = regexp.MustCompile(`\A[A-Za-z0-9._-]{1,31}\$?\z`)

var hostRE = regexp.MustCompile(`\A[A-Za-z0-9]([A-Za-z0-9.-]{0,252})\z`)

var allowedMethods = []string{
	"publickey",
	"password",
	"keyboard-interactive/pam",
	"gssapi-with-mic",
	"hostbased",
}

// Event is a successful SSH login.
//
// Host is the journal's _HOSTNAME, or empty if it is not a plain hostname.
type Event struct {
	User   string
	Method string
	Addr   netip.Addr
	Port   uint16
	Time   time.Time
	Host   string
}

// Config selects which journal entries are trusted as sshd output.
type Config struct {
	// Units lists the accepted _SYSTEMD_UNIT values.
	Units []string
	// Comms lists the accepted _COMM values.
	Comms []string
	// Exes lists the accepted _EXE values. Unlike _COMM, which a process can
	// rename itself to, _EXE is the executable path recorded by the kernel.
	Exes []string
}

// DefaultConfig returns the configuration for OpenSSH 9.8 and later on RHEL
// 10, where authentication is logged by the sshd-session binary.
func DefaultConfig() Config {
	return Config{
		Units: []string{"sshd.service"},
		Comms: []string{"sshd-session"},
		Exes:  []string{"/usr/libexec/openssh/sshd-session"},
	}
}

// Parser extracts login events from journal entries.
type Parser struct {
	units []string
	comms []string
	exes  []string
}

// NewParser returns a Parser that trusts the sources listed in cfg.
func NewParser(cfg Config) *Parser {
	return &Parser{
		units: slices.Clone(cfg.Units),
		comms: slices.Clone(cfg.Comms),
		exes:  slices.Clone(cfg.Exes),
	}
}

// Parse converts a journal entry into a login Event. It reports ok=false
// without an error for entries that are not successful logins. An entry that
// looks like a successful login but comes from an untrusted source yields an
// error wrapping ErrUntrustedSource; a trusted one that fails validation
// yields an error wrapping ErrMalformed.
func (p *Parser) Parse(e journal.Entry) (Event, bool, error) {
	msg := e.Fields["MESSAGE"]
	if !strings.HasPrefix(msg, acceptedPrefix) {
		return Event{}, false, nil
	}
	if err := p.checkSource(e); err != nil {
		return Event{}, false, err
	}

	m := acceptedRE.FindStringSubmatch(msg)
	if m == nil {
		return Event{}, false, fmt.Errorf("%w: unexpected format", ErrMalformed)
	}
	method, user, rawAddr, rawPort := m[1], m[2], m[3], m[4]

	if !slices.Contains(allowedMethods, method) {
		return Event{}, false, fmt.Errorf("%w: unknown method %q", ErrMalformed, method)
	}
	if !userRE.MatchString(user) {
		return Event{}, false, fmt.Errorf("%w: invalid user %q", ErrMalformed, user)
	}
	addr, err := netip.ParseAddr(rawAddr)
	if err != nil || addr.Zone() != "" {
		return Event{}, false, fmt.Errorf("%w: invalid address %q", ErrMalformed, rawAddr)
	}
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || port == 0 {
		return Event{}, false, fmt.Errorf("%w: invalid port %q", ErrMalformed, rawPort)
	}

	return Event{
		User:   user,
		Method: method,
		Addr:   addr,
		Port:   uint16(port),
		Time:   e.Realtime,
		Host:   validHost(e.Fields["_HOSTNAME"]),
	}, true, nil
}

// validHost returns h if it is a plain hostname and "" otherwise. An odd
// hostname does not reject the event because the login itself is verified
// and must still be reported.
func validHost(h string) string {
	if !hostRE.MatchString(h) {
		return ""
	}
	return h
}

func (p *Parser) checkSource(e journal.Entry) error {
	uid := e.Fields["_UID"]
	unit := e.Fields["_SYSTEMD_UNIT"]
	comm := e.Fields["_COMM"]
	exe := e.Fields["_EXE"]
	if uid == "0" && slices.Contains(p.units, unit) && slices.Contains(p.comms, comm) && slices.Contains(p.exes, exe) {
		return nil
	}
	return fmt.Errorf("%w: uid=%q unit=%q comm=%q exe=%q", ErrUntrustedSource, uid, unit, comm, exe)
}

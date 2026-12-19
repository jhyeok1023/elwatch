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
	`\AAccepted (\S+) for (\S+) from (\S+) port ([0-9]{1,5}) ssh2(?:: ([^\n]*))?\z`)

// verboseAcceptedREs match the "Accepted ..." lines that sshd logs at
// LogLevel VERBOSE while it checks a key or certificate (auth2-pubkeyfile.c,
// auth2-pubkey.c and auth2-hostbased.c in OpenSSH 9.6p1). The login itself is
// logged separately as "Accepted <method> for ...", so these are not events.
// None of them can match a login line, whose third token is "for".
var verboseAcceptedREs = []*regexp.Regexp{
	regexp.MustCompile(`\AAccepted key [A-Z0-9-]+ \S+ found at [^\n]+\z`),
	regexp.MustCompile(`\AAccepted certificate ID "[^\n]*" \(serial [0-9]+\) signed by CA [A-Z0-9-]+ \S+ found at [^\n]+\z`),
	regexp.MustCompile(`\AAccepted certificate ID "[^\n]*" \(serial [0-9]+\) signed by [A-Z0-9-]+ CA \S+ via [^\n]+\z`),
	regexp.MustCompile(`\AAccepted certificate ID "[^\n]*" signed by [A-Z0-9-]+ CA \S+ from [^\n]+\z`),
	regexp.MustCompile(`\AAccepted [A-Z0-9-]+ public key \S+ from [^\n]+\z`),
}

var userRE = regexp.MustCompile(`\A[A-Za-z0-9._-]{1,31}\$?\z`)

var fingerprintRE = regexp.MustCompile(`\ASHA256:[A-Za-z0-9+/]{43}\z`)

var signatureCountRE = regexp.MustCompile(`\Asignature count = [0-9]{1,10}\z`)

var allowedKeyTypes = []string{
	"RSA",
	"ECDSA",
	"ED25519",
	"ECDSA-SK",
	"ED25519-SK",
}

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
// KeyFingerprint is the SHA256 fingerprint of the key used for a publickey
// login, or empty if the method is not publickey or the key information did
// not match the expected format.
type Event struct {
	User           string
	Method         string
	Addr           netip.Addr
	Port           uint16
	Time           time.Time
	Host           string
	KeyFingerprint string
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
// yields an error wrapping ErrMalformed. The key and certificate lines that
// sshd logs at LogLevel VERBOSE are not logins and yield ok=false without an
// error.
func (p *Parser) Parse(e journal.Entry) (Event, bool, error) {
	msg := e.Fields["MESSAGE"]
	if !strings.HasPrefix(msg, acceptedPrefix) {
		return Event{}, false, nil
	}
	if err := p.checkSource(e); err != nil {
		return Event{}, false, err
	}

	// Skipping happens only after the source check so that a forged copy of
	// these lines from another process is still reported.
	if isVerboseAccepted(msg) {
		return Event{}, false, nil
	}

	m := acceptedRE.FindStringSubmatch(msg)
	if m == nil {
		return Event{}, false, fmt.Errorf("%w: unexpected format", ErrMalformed)
	}
	method, user, rawAddr, rawPort, info := m[1], m[2], m[3], m[4], m[5]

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

	ev := Event{
		User:   user,
		Method: method,
		Addr:   addr,
		Port:   uint16(port),
		Time:   e.Realtime,
		Host:   journal.ValidHost(e.Fields["_HOSTNAME"]),
	}
	if method == "publickey" {
		ev.KeyFingerprint = keyFingerprint(info)
	}
	return ev, true, nil
}

// isVerboseAccepted reports whether msg is one of the key or certificate lines
// that sshd logs at LogLevel VERBOSE.
func isVerboseAccepted(msg string) bool {
	return slices.ContainsFunc(verboseAcceptedREs, func(re *regexp.Regexp) bool {
		return re.MatchString(msg)
	})
}

// keyFingerprint extracts the key's own fingerprint from the key information
// sshd appends to a publickey login, or returns empty if it does not match
// the expected format. Only the first two tokens are read because, for a
// certificate, the text after them includes the certificate's key ID, which
// is chosen at signing time and may contain spaces.
func keyFingerprint(info string) string {
	parts := strings.SplitN(info, " ", 3)
	if len(parts) < 2 {
		return ""
	}
	keyType, fp := parts[0], parts[1]
	baseType, isCert := strings.CutSuffix(keyType, "-CERT")
	if !isCert && strings.HasSuffix(baseType, "-SK") && len(parts) == 3 && signatureCountRE.MatchString(parts[2]) {
		// sshd appends the counter of a security key to the fingerprint.
		if trimmed, ok := strings.CutSuffix(fp, ","); ok {
			fp, parts = trimmed, parts[:2]
		}
	}
	if !slices.Contains(allowedKeyTypes, baseType) || !fingerprintRE.MatchString(fp) {
		return ""
	}
	switch {
	case isCert && (len(parts) < 3 || !strings.HasPrefix(parts[2], "ID ")):
		return ""
	case !isCert && len(parts) > 2:
		return ""
	}
	return fp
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

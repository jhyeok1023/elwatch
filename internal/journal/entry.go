// Package journal defines the systemd journal entry representation shared by
// the event parsers.
package journal

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

var hostRE = regexp.MustCompile(`\A[A-Za-z0-9]([A-Za-z0-9.-]{0,252})\z`)

// Entry is a single systemd journal entry.
//
// Fields holds the raw journal fields keyed by name, such as MESSAGE and
// _UID. Fields whose names begin with an underscore are set by journald
// itself and cannot be forged by the logging process; parsers must check them
// before trusting MESSAGE.
type Entry struct {
	Fields   map[string]string
	Realtime time.Time
	Cursor   string
}

// Sanitize replaces invalid UTF-8, control characters other than tab, Unicode
// format characters (such as bidirectional overrides), and the Unicode line
// and paragraph separators (U+2028, U+2029) with U+FFFD so that journal
// content cannot inject terminal or layout control into notifications.
func Sanitize(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return '�'
		}
		return r
	}, s)
}

// ValidHost returns h if it is a plain hostname and "" otherwise. An odd
// _HOSTNAME must not reject an otherwise verified event, so callers report it
// as unknown instead.
func ValidHost(h string) string {
	if !hostRE.MatchString(h) {
		return ""
	}
	return h
}

// Package journal defines the systemd journal entry representation shared by
// the event parsers.
package journal

import (
	"strings"
	"time"
	"unicode"
)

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

// Sanitize replaces invalid UTF-8, control characters other than tab, and
// Unicode format characters (such as bidirectional overrides) with U+FFFD so
// that journal content cannot inject terminal or layout control into
// notifications.
func Sanitize(s string) string {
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

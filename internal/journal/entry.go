// Package journal defines the systemd journal entry representation shared by
// the event parsers.
package journal

import "time"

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

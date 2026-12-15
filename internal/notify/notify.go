// Package notify defines channel-neutral types for delivering alerts.
package notify

import (
	"context"
	"time"
)

// Notifier delivers a Message to a notification channel.
//
// Implementations escape Message text for their channel and must not include
// secrets such as webhook URLs in returned errors.
type Notifier interface {
	Notify(ctx context.Context, m Message) error
}

// Message is a channel-neutral alert. All text is raw and unescaped.
type Message struct {
	Title    string
	Severity Severity
	Fields   []Field
	Body     string
	// Preformatted reports that Body relies on its whitespace, as in a
	// plain-text table.
	Preformatted bool
	// Sections are grouped lists shown after Body.
	Sections []Section
	Time     time.Time
}

// Field is a named value attached to a Message.
type Field struct {
	Name  string
	Value string
	// Short reports that the value is short enough to share a row with other
	// fields.
	Short bool
	// Literal reports that Value is an identifier, such as an address, to be
	// read character by character.
	Literal bool
}

// Section is a titled list of items in a Message.
type Section struct {
	Title string
	Items []Item
}

// Item is one entry of a Section. Value is an identifier, such as a version,
// and Note is secondary detail.
type Item struct {
	Name  string
	Value string
	Note  string
}

// Severity classifies how urgent a Message is.
type Severity int

// Severity levels, ordered from least to most urgent.
const (
	SeverityInfo Severity = iota
	SeverityWarning
	SeverityCritical
)

// String returns the lowercase name of s.
func (s Severity) String() string {
	switch s {
	case SeverityInfo:
		return "info"
	case SeverityWarning:
		return "warning"
	case SeverityCritical:
		return "critical"
	default:
		return "unknown"
	}
}

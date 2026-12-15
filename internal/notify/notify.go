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
	Time     time.Time
}

// Field is a named value attached to a Message.
type Field struct {
	Name  string
	Value string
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

// Package discord implements a notify.Notifier that posts to a Discord webhook.
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jhyeok1023/elwatch/internal/notify"
)

// Discord embed limits, counted in characters.
const (
	maxTitle       = 256
	maxDescription = 4096
	maxFieldName   = 256
	maxFieldValue  = 1024
	maxFields      = 25
	maxEmbedTotal  = 6000

	ellipsis = "…"

	defaultTimeout = 10 * time.Second
	maxDrainBytes  = 4 << 10
)

// Embed colors by severity.
const (
	colorInfo     = 0x3498DB
	colorWarning  = 0xF1C40F
	colorCritical = 0xE74C3C
)

// StatusError reports an unexpected HTTP status from the webhook endpoint.
// The response body is intentionally omitted.
type StatusError struct {
	StatusCode int
}

// Error implements the error interface.
func (e *StatusError) Error() string {
	return fmt.Sprintf("discord: webhook returned status %d", e.StatusCode)
}

// RateLimitError reports that Discord answered 429 Too Many Requests.
type RateLimitError struct {
	// RetryAfter is the delay requested by the Retry-After header. It is zero
	// if the header was missing or malformed.
	RetryAfter time.Duration
}

// Error implements the error interface.
func (e *RateLimitError) Error() string {
	return fmt.Sprintf("discord: rate limited, retry after %s", e.RetryAfter)
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient sets the HTTP client used for requests. The client should
// have a Timeout; it must not disable TLS verification. Its CheckRedirect is
// ignored: the Client never follows redirects.
func WithHTTPClient(c *http.Client) Option {
	return func(cl *Client) { cl.httpClient = c }
}

// withAllowHTTP permits plain http URLs so tests can use httptest servers.
func withAllowHTTP() Option {
	return func(cl *Client) { cl.allowHTTP = true }
}

// Client posts notifications to a Discord webhook. It implements
// notify.Notifier.
type Client struct {
	webhookURL string
	httpClient *http.Client
	allowHTTP  bool
}

var _ notify.Notifier = (*Client)(nil)

// New returns a Client for webhookURL, which must be an https URL. The
// returned error never contains the URL.
func New(webhookURL string, opts ...Option) (*Client, error) {
	c := &Client{
		webhookURL: webhookURL,
		httpClient: &http.Client{Timeout: defaultTimeout},
	}
	for _, opt := range opts {
		opt(c)
	}
	hc := *c.httpClient
	hc.CheckRedirect = noRedirect
	c.httpClient = &hc

	u, err := url.Parse(webhookURL)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("discord: parse webhook URL: %w", err)
	}
	if u.Host == "" || (u.Scheme != "https" && !(c.allowHTTP && u.Scheme == "http")) {
		return nil, errors.New("discord: webhook URL must be an absolute https URL")
	}
	return c, nil
}

type payload struct {
	Embeds          []embed         `json:"embeds"`
	AllowedMentions allowedMentions `json:"allowed_mentions"`
}

type allowedMentions struct {
	Parse []string `json:"parse"`
}

type embed struct {
	Title       string  `json:"title,omitempty"`
	Description string  `json:"description,omitempty"`
	Color       int     `json:"color"`
	Timestamp   string  `json:"timestamp,omitempty"`
	Fields      []field `json:"fields,omitempty"`
}

type field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Notify posts m to the webhook. It does not retry; on HTTP 429 it returns a
// *RateLimitError and on other non-2xx statuses a *StatusError.
func (c *Client) Notify(ctx context.Context, m notify.Message) error {
	body, err := json.Marshal(buildPayload(m))
	if err != nil {
		return fmt.Errorf("discord: marshal payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.webhookURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("discord: create request: %w", scrubURL(err))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("discord: send request: %w", scrubURL(err))
	}
	defer resp.Body.Close()
	// Draining lets the connection be reused.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBytes))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return &RateLimitError{RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	default:
		return &StatusError{StatusCode: resp.StatusCode}
	}
}

// noRedirect stops redirects because a 307 or 308 response would make the
// client resend the alert body to a host other than the configured webhook.
func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// scrubURL returns the cause of a *url.Error, whose message would otherwise
// embed the secret webhook URL.
func scrubURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

func parseRetryAfter(v string) time.Duration {
	secs, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(secs) || secs < 0 || secs > 24*3600 {
		return 0
	}
	return time.Duration(secs * float64(time.Second))
}

func buildPayload(m notify.Message) payload {
	e := embed{
		Title:       truncate(escape(m.Title), maxTitle),
		Description: truncate(escape(m.Body), maxDescription),
		Color:       color(m.Severity),
	}
	if !m.Time.IsZero() {
		e.Timestamp = m.Time.UTC().Format(time.RFC3339)
	}
	for _, f := range m.Fields {
		if len(e.Fields) == maxFields {
			break
		}
		e.Fields = append(e.Fields, field{
			Name:  nonEmpty(truncate(escape(f.Name), maxFieldName)),
			Value: nonEmpty(truncate(escape(f.Value), maxFieldValue)),
		})
	}
	fitTotal(&e)
	return payload{Embeds: []embed{e}, AllowedMentions: allowedMentions{Parse: []string{}}}
}

// nonEmpty returns a zero-width space for empty s because Discord rejects
// empty field names and values.
func nonEmpty(s string) string {
	if s == "" {
		return "\u200b"
	}
	return s
}

// fitTotal drops trailing fields, then shrinks the description, until the
// embed is within Discord's combined character limit.
func fitTotal(e *embed) {
	total := func() int {
		n := runeLen(e.Title) + runeLen(e.Description)
		for _, f := range e.Fields {
			n += runeLen(f.Name) + runeLen(f.Value)
		}
		return n
	}
	for len(e.Fields) > 0 && total() > maxEmbedTotal {
		e.Fields = e.Fields[:len(e.Fields)-1]
	}
	if over := total() - maxEmbedTotal; over > 0 {
		e.Description = truncate(e.Description, max(0, runeLen(e.Description)-over))
	}
}

func color(s notify.Severity) int {
	switch s {
	case notify.SeverityWarning:
		return colorWarning
	case notify.SeverityCritical:
		return colorCritical
	default:
		return colorInfo
	}
}

func runeLen(s string) int { return len([]rune(s)) }

// escape neutralizes Discord markdown and mentions in untrusted text.
func escape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\\', '*', '_', '~', '`', '|', '>', '#', '-', '[', ']', '(', ')', '<', '!':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '@':
			// A zero-width space stops @everyone and @here from resolving even
			// if allowed_mentions were ignored.
			b.WriteString("@\u200b")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// truncate shortens escaped text s to at most limit characters, ending with an
// ellipsis. Every backslash in escaped text introduces a two-character escape
// sequence, which is never split.
func truncate(s string, limit int) string {
	if runeLen(s) <= limit {
		return s
	}
	if limit <= 0 {
		return ""
	}
	budget := limit - runeLen(ellipsis)
	var b strings.Builder
	used := 0
	rs := []rune(s)
	for i := 0; i < len(rs); {
		n := 1
		if rs[i] == '\\' && i+1 < len(rs) {
			n = 2
		}
		if used+n > budget {
			break
		}
		b.WriteString(string(rs[i : i+n]))
		used += n
		i += n
	}
	b.WriteString(ellipsis)
	return b.String()
}

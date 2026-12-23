// Package heartbeat sends liveness signals to a Healthchecks.io check.
package heartbeat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 4 << 10

	// Healthchecks.io answers 200 even to a ping it does not record. Only the
	// body tells the difference.
	acceptedBody = "OK"
	notFoundBody = "OK (not found)"
)

// ErrCheckNotFound reports that no check matches the ping URL.
var ErrCheckNotFound = errors.New("heartbeat: check not found")

// ErrPingIgnored reports that the service answered the ping but did not confirm
// that it was recorded, as when it is rate limited. The response body is
// intentionally omitted.
var ErrPingIgnored = errors.New("heartbeat: ping was not accepted")

// StatusError reports an unexpected HTTP status from the ping endpoint. The
// response body is intentionally omitted.
type StatusError struct {
	StatusCode int
}

// Error implements the error interface.
func (e *StatusError) Error() string {
	return fmt.Sprintf("heartbeat: ping returned status %d", e.StatusCode)
}

// Option configures a Client.
type Option func(*Client)

// withAllowHTTP permits plain http URLs so tests can use httptest servers.
func withAllowHTTP() Option {
	return func(cl *Client) { cl.allowHTTP = true }
}

// Client sends pings to a Healthchecks.io check.
type Client struct {
	pingURL    *url.URL
	httpClient *http.Client
	allowHTTP  bool
}

// New returns a Client for pingURL, which must be an absolute https URL. The
// returned error never contains the URL, because the URL is a secret.
func New(pingURL string, opts ...Option) (*Client, error) {
	c := &Client{httpClient: &http.Client{Timeout: defaultTimeout, CheckRedirect: noRedirect}}
	for _, opt := range opts {
		opt(c)
	}

	u, err := url.Parse(pingURL)
	if err != nil {
		// The parse error is dropped because even its cause can quote parts of
		// the URL, such as an invalid port.
		return nil, errors.New("heartbeat: ping URL is malformed")
	}
	if u.Host == "" || (u.Scheme != "https" && !(c.allowHTTP && u.Scheme == "http")) {
		return nil, errors.New("heartbeat: ping URL must be an absolute https URL")
	}
	c.pingURL = u
	return c, nil
}

// Ping reports that the agent is healthy. It does not retry. Any status other
// than 200 is returned as a *StatusError, and a ping that the service did not
// record as ErrCheckNotFound or ErrPingIgnored.
func (c *Client) Ping(ctx context.Context) error {
	return c.post(ctx, c.pingURL)
}

// Fail reports that the agent is running but failing. It returns the same
// errors as Ping.
func (c *Client) Fail(ctx context.Context) error {
	u := *c.pingURL
	u.Path = strings.TrimSuffix(u.Path, "/") + "/fail"
	if u.RawPath != "" {
		u.RawPath = strings.TrimSuffix(u.RawPath, "/") + "/fail"
	}
	return c.post(ctx, &u)
}

func (c *Client) post(ctx context.Context, u *url.URL) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return fmt.Errorf("heartbeat: create request: %w", scrubURL(err))
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("heartbeat: send request: %w", scrubURL(err))
	}
	defer resp.Body.Close()
	// Reading the body of any response lets the connection be reused.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))

	if resp.StatusCode != http.StatusOK {
		return &StatusError{StatusCode: resp.StatusCode}
	}
	if err != nil {
		return fmt.Errorf("heartbeat: read response: %w", scrubURL(err))
	}
	switch strings.TrimSpace(string(body)) {
	case acceptedBody:
		return nil
	case notFoundBody:
		return ErrCheckNotFound
	default:
		return ErrPingIgnored
	}
}

// noRedirect stops redirects so that the secret ping URL is never followed to
// another host.
func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// scrubURL returns the cause of a *url.Error, whose message would otherwise
// embed the secret ping URL.
func scrubURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

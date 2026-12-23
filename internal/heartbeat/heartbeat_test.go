package heartbeat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const secret = "SECRETTOKEN"

type recorder struct {
	mu   sync.Mutex
	reqs []string
}

func (r *recorder) add(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req.Method+" "+req.URL.RequestURI())
}

func (r *recorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.reqs...)
}

func newServer(t *testing.T, status int) (*httptest.Server, *recorder) {
	t.Helper()
	body := "body with " + secret
	if status == http.StatusOK {
		body = "OK"
	}
	return newBodyServer(t, status, body)
}

func newBodyServer(t *testing.T, status int, body string) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func TestPingAndFail(t *testing.T) {
	tests := []struct {
		name     string
		suffix   string
		wantPing string
		wantFail string
	}{
		{"plain", "/ping/" + secret, "POST /ping/" + secret, "POST /ping/" + secret + "/fail"},
		{"trailing slash", "/ping/" + secret + "/", "POST /ping/" + secret + "/", "POST /ping/" + secret + "/fail"},
		{"query", "/ping/" + secret + "?create=1", "POST /ping/" + secret + "?create=1", "POST /ping/" + secret + "/fail?create=1"},
		{"encoded path", "/ping/a%2Fb", "POST /ping/a%2Fb", "POST /ping/a%2Fb/fail"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, rec := newServer(t, http.StatusOK)
			c, err := New(srv.URL+tt.suffix, withAllowHTTP())
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := c.Ping(context.Background()); err != nil {
				t.Errorf("Ping: %v", err)
			}
			if err := c.Fail(context.Background()); err != nil {
				t.Errorf("Fail: %v", err)
			}
			got := rec.got()
			if len(got) != 2 || got[0] != tt.wantPing || got[1] != tt.wantFail {
				t.Errorf("requests = %q, want [%q %q]", got, tt.wantPing, tt.wantFail)
			}
		})
	}
}

func TestUnexpectedStatus(t *testing.T) {
	for _, code := range []int{201, 204, 404, 429, 500} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv, _ := newServer(t, code)
			c, err := New(srv.URL+"/ping/"+secret, withAllowHTTP())
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			for name, call := range map[string]func(context.Context) error{"Ping": c.Ping, "Fail": c.Fail} {
				err := call(context.Background())
				var se *StatusError
				if !errors.As(err, &se) || se.StatusCode != code {
					t.Errorf("%s = %v, want StatusError %d", name, err, code)
				}
				if err != nil && strings.Contains(err.Error(), secret) {
					t.Errorf("%s error leaks secret: %v", name, err)
				}
			}
		})
	}
}

func TestPingNotRecorded(t *testing.T) {
	tests := []struct {
		name, body string
		want       error
	}{
		{"accepted", "OK", nil},
		{"trailing newline", "OK\n", nil},
		{"unknown check", "OK (not found)", ErrCheckNotFound},
		{"rate limited", "OK (rate limited)", ErrPingIgnored},
		{"other page", "<html>" + secret, ErrPingIgnored},
		{"empty", "", ErrPingIgnored},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := newBodyServer(t, http.StatusOK, tt.body)
			c, err := New(srv.URL+"/ping/"+secret, withAllowHTTP())
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			for name, call := range map[string]func(context.Context) error{"Ping": c.Ping, "Fail": c.Fail} {
				err := call(context.Background())
				if !errors.Is(err, tt.want) {
					t.Errorf("%s = %v, want %v", name, err, tt.want)
				}
				if err != nil && strings.Contains(err.Error(), secret) {
					t.Errorf("%s error leaks secret: %v", name, err)
				}
			}
		})
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	target, rec := newServer(t, http.StatusOK)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/elsewhere", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)

	c, err := New(redirector.URL+"/ping/"+secret, withAllowHTTP())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	err = c.Ping(context.Background())
	var se *StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("Ping = %v, want StatusError 307", err)
	}
	if got := rec.got(); len(got) != 0 {
		t.Errorf("redirect target received %q", got)
	}
}

func TestConnectionErrorHidesURL(t *testing.T) {
	srv, _ := newServer(t, http.StatusOK)
	base := srv.URL
	srv.Close()

	c, err := New(base+"/ping/"+secret, withAllowHTTP())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for name, call := range map[string]func(context.Context) error{"Ping": c.Ping, "Fail": c.Fail} {
		err := call(context.Background())
		if err == nil {
			t.Fatalf("%s to closed server succeeded", name)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), base) {
			t.Errorf("%s error leaks URL: %v", name, err)
		}
	}
}

func TestNewValidation(t *testing.T) {
	tests := []struct {
		name string
		url  string
		opts []Option
		ok   bool
	}{
		{"https", "https://hc-ping.com/" + secret, nil, true},
		{"http rejected", "http://hc-ping.com/" + secret, nil, false},
		{"http allowed in tests", "http://hc-ping.com/" + secret, []Option{withAllowHTTP()}, true},
		{"relative", "/ping/" + secret, nil, false},
		{"no host", "https:///" + secret, nil, false},
		{"other scheme", "ftp://hc-ping.com/" + secret, []Option{withAllowHTTP()}, false},
		{"malformed", "https://hc-ping.com:" + secret + "/x", nil, false},
		{"empty", "", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.url, tt.opts...)
			if (err == nil) != tt.ok {
				t.Fatalf("New error = %v, want ok=%v", err, tt.ok)
			}
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("error leaks input: %v", err)
			}
		})
	}
}

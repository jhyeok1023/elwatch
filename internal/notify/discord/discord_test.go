package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jhyeok1023/elwatch/internal/notify"
)

func newTestClient(t *testing.T, srv *httptest.Server, opts ...Option) *Client {
	t.Helper()
	c, err := New(srv.URL+"/api/webhooks/1/secret-token", append([]Option{withAllowHTTP()}, opts...)...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestNewValidation(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"https", "https://discord.com/api/webhooks/1/x", false},
		{"http rejected", "http://discord.com/api/webhooks/1/x", true},
		{"no scheme", "discord.com/api/webhooks/1/x", true},
		{"empty", "", true},
		{"bad url", "https://disc\x7ford.com/secret-token", true},
		{"token as port", "https://discord.com:secret-token", true},
		{"token after port", "https://discord.com:443:secret-token/x", true},
		{"token after IPv6 host", "https://[::1]secret-token/x", true},
		{"bad escape", "https://discord.com%zzsecret-token/x", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.url)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "secret-token") {
				t.Errorf("error leaks URL: %v", err)
			}
		})
	}
}

func TestNotifyPayload(t *testing.T) {
	var got map[string]any
	var contentType, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType, method = r.Header.Get("Content-Type"), r.Method
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	ts := time.Date(2026, 12, 15, 9, 0, 0, 0, time.FixedZone("KST", 9*3600))
	err := newTestClient(t, srv).Notify(context.Background(), notify.Message{
		Title:    "SSH login",
		Severity: notify.SeverityCritical,
		Fields:   []notify.Field{{Name: "User", Value: "root"}},
		Body:     "body",
		Time:     ts,
	})
	if err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if method != http.MethodPost || contentType != "application/json" {
		t.Errorf("method=%q content-type=%q", method, contentType)
	}
	am, ok := got["allowed_mentions"].(map[string]any)
	if !ok {
		t.Fatalf("allowed_mentions missing: %v", got)
	}
	if parse, ok := am["parse"].([]any); !ok || len(parse) != 0 {
		t.Errorf("allowed_mentions.parse = %v, want empty array", am["parse"])
	}
	embeds := got["embeds"].([]any)
	if len(embeds) != 1 {
		t.Fatalf("embeds = %d, want 1", len(embeds))
	}
	e := embeds[0].(map[string]any)
	if e["title"] != "SSH login" || e["description"] != "body" {
		t.Errorf("title/description = %v/%v", e["title"], e["description"])
	}
	if e["color"] != float64(colorCritical) {
		t.Errorf("color = %v", e["color"])
	}
	if e["timestamp"] != "2026-12-15T00:00:00Z" {
		t.Errorf("timestamp = %v", e["timestamp"])
	}
	fields := e["fields"].([]any)
	f := fields[0].(map[string]any)
	if f["name"] != "User" || f["value"] != "root" {
		t.Errorf("field = %v", f)
	}
}

func TestEscape(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "hello world", "hello world"},
		{"markdown", "*b* _i_ ~s~ `c` ||s||", `\*b\* \_i\_ \~s\~ \` + "`c\\`" + ` \|\|s\|\|`},
		{"backslash", `a\b`, `a\\b`},
		{"heading and quote", "# h\n> q\n- l", "\\# h\n\\> q\n\\- l"},
		{"link", "[x](http://e)", `\[x\]\(http://e\)`},
		{"everyone", "@everyone", "@\u200beveryone"},
		{"here", "@here", "@\u200bhere"},
		{"user mention", "<@123>", "\\<@\u200b123\\>"},
		{"role mention", "<@&123>", "\\<@\u200b&123\\>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := escape(tt.in); got != tt.want {
				t.Errorf("escape(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestTruncate(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		limit int
		want  string
	}{
		{"short", "abc", 5, "abc"},
		{"exact", "abcde", 5, "abcde"},
		{"long", "abcdefgh", 5, "abcd…"},
		{"runes", "한글한글한글", 4, "한글한…"},
		{"escape not split", `ab\*cd`, 4, "ab…"},
		{"escape kept whole", `ab\*cd`, 5, `ab\*…`},
		{"zero", "abc", 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncate(tt.in, tt.limit)
			if got != tt.want {
				t.Errorf("truncate(%q, %d) = %q, want %q", tt.in, tt.limit, got, tt.want)
			}
			if runeLen(got) > tt.limit {
				t.Errorf("result longer than limit")
			}
		})
	}
}

func TestTruncateNoDanglingBackslash(t *testing.T) {
	in := escape(strings.Repeat(`\`, 3000))
	for limit := 1; limit < 40; limit++ {
		got := strings.TrimSuffix(truncate(in, limit), ellipsis)
		if n := len(got) - len(strings.TrimRight(got, `\`)); n%2 != 0 {
			t.Fatalf("limit %d: dangling backslash in %q", limit, got)
		}
	}
}

func TestBuildPayloadLimits(t *testing.T) {
	long := strings.Repeat("x", 5000)
	var fields []notify.Field
	for range 40 {
		fields = append(fields, notify.Field{Name: long, Value: long})
	}
	p := buildPayload(notify.Message{Title: long, Body: long, Fields: fields})
	e := p.Embeds[0]

	if runeLen(e.Title) != maxTitle {
		t.Errorf("title = %d", runeLen(e.Title))
	}
	if len(e.Fields) > maxFields {
		t.Errorf("fields = %d", len(e.Fields))
	}
	total := runeLen(e.Title) + runeLen(e.Description)
	for _, f := range e.Fields {
		if runeLen(f.Name) > maxFieldName || runeLen(f.Value) > maxFieldValue {
			t.Errorf("field too long: %d/%d", runeLen(f.Name), runeLen(f.Value))
		}
		total += runeLen(f.Name) + runeLen(f.Value)
	}
	if total > maxEmbedTotal {
		t.Errorf("total = %d, want <= %d", total, maxEmbedTotal)
	}
}

func TestBuildPayloadDescriptionLimit(t *testing.T) {
	p := buildPayload(notify.Message{Body: strings.Repeat("y", 10000)})
	if n := runeLen(p.Embeds[0].Description); n != maxDescription {
		t.Errorf("description = %d, want %d", n, maxDescription)
	}
}

func TestBuildPayloadEmptyField(t *testing.T) {
	f := buildPayload(notify.Message{Fields: []notify.Field{{}}}).Embeds[0].Fields[0]
	if f.Name == "" || f.Value == "" {
		t.Errorf("empty field not replaced: %+v", f)
	}
}

func TestBuildPayloadFieldLayout(t *testing.T) {
	got := buildPayload(notify.Message{Fields: []notify.Field{
		{Name: "Host", Value: "web_1", Short: true},
		{Name: "Addr", Value: "[2001:db8::1]:22", Literal: true},
		{Name: "Blank", Value: " ", Literal: true},
	}}).Embeds[0].Fields
	want := []field{
		{Name: "Host", Value: `web\_1`, Inline: true},
		{Name: "Addr", Value: "`[2001:db8::1]:22`"},
		{Name: "Blank", Value: "\u200b"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("fields = %+v, want %+v", got, want)
	}
}

func TestBuildPayloadSections(t *testing.T) {
	m := notify.Message{Sections: []notify.Section{
		{Title: "Installing", Items: []notify.Item{{Name: "kernel", Value: "6.12.0-1", Note: "x86_64"}}},
		{Title: "Upgrading", Items: []notify.Item{{Name: "a"}, {Name: "b_c", Value: "2~rc1"}}},
	}}
	want := "**Installing** (1)\n• **kernel** `6.12.0-1` x86\\_64\n\n" +
		"**Upgrading** (2)\n• **a**\n• **b\\_c** `2~rc1`"
	if got := buildPayload(m).Embeds[0].Description; got != want {
		t.Errorf("description = %q, want %q", got, want)
	}

	m.Body = "intro"
	if got := buildPayload(m).Embeds[0].Description; got != "intro\n\n"+want {
		t.Errorf("description with body = %q", got)
	}
}

func TestRenderSectionsOmitsWholeItems(t *testing.T) {
	const items = 30
	sections := make([]notify.Section, 2)
	for i := range items {
		s := &sections[i%2]
		s.Title = fmt.Sprintf("S%d", i%2)
		s.Items = append(s.Items, notify.Item{Name: fmt.Sprintf("pkg%d", i), Value: "1.0", Note: "noarch"})
	}
	full := renderSections(sections, maxDescription)
	if strings.Contains(full, ellipsis) || strings.Count(full, "•") != items {
		t.Fatalf("full rendering = %q", full)
	}
	for limit := range runeLen(full) + 1 {
		got := renderSections(sections, limit)
		if runeLen(got) > limit {
			t.Fatalf("limit %d: length %d", limit, runeLen(got))
		}
		if limit == runeLen(full) {
			if got != full {
				t.Errorf("exact limit: got %q", got)
			}
			continue
		}
		if got == "" {
			continue
		}
		shown := strings.Count(got, "•")
		if want := fmt.Sprintf("… +%d", items-shown); !strings.HasSuffix(got, want) {
			t.Fatalf("limit %d: %q does not end with %q", limit, got, want)
		}
		if strings.Count(got, "noarch") != shown {
			t.Fatalf("limit %d: partial item in %q", limit, got)
		}
	}
}

func TestBuildPayloadManyPackagesKeepsFields(t *testing.T) {
	var items []notify.Item
	for i := range 500 {
		items = append(items, notify.Item{Name: fmt.Sprintf("package-%d", i), Value: "6.12.0-264.25.1.el10_3", Note: "x86_64"})
	}
	e := buildPayload(notify.Message{
		Title:    "updates",
		Fields:   []notify.Field{{Name: "Host", Value: "odyssey"}},
		Sections: []notify.Section{{Title: "Upgrading", Items: items}},
	}).Embeds[0]
	if len(e.Fields) != 1 || e.Fields[0].Value != "odyssey" {
		t.Errorf("fields = %+v", e.Fields)
	}
	if n := runeLen(e.Description); n == 0 || n > maxDescription {
		t.Errorf("description = %d characters", n)
	}
}

func TestBuildPayloadPreformatted(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{"keeps alignment", "a   b\nc_d e", "```\na   b\nc_d e\n```"},
		{"cannot close block", "```\n@everyone [x](http://e)", "```\n'''\n@\u200beveryone [x](http://e)\n```"},
		{"blank", " \n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildPayload(notify.Message{Body: tt.body, Preformatted: true}).Embeds[0].Description
			if got != tt.want {
				t.Errorf("description = %q, want %q", got, tt.want)
			}
		})
	}

	got := buildPayload(notify.Message{Body: strings.Repeat("z", 10000), Preformatted: true}).Embeds[0].Description
	if runeLen(got) != maxDescription || !strings.HasSuffix(got, ellipsis+codeFenceClose) {
		t.Errorf("long body: %d characters, ends with %q", runeLen(got), got[len(got)-10:])
	}
}

func TestCodeSpan(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		limit int
		want  string
	}{
		{"plain", "1.0~rc1-2", 20, "`1.0~rc1-2`"},
		{"cannot close span", "a` **b** `c", 20, "`a' **b** 'c`"},
		{"single line", "a\r\nb", 20, "`a  b`"},
		{"mention", "<@123>", 20, "`<@\u200b123>`"},
		{"truncated", "abcdefgh", 6, "`abc…`"},
		{"blank", " \n", 20, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := codeSpan(tt.in, tt.limit); got != tt.want {
				t.Errorf("codeSpan(%q, %d) = %q, want %q", tt.in, tt.limit, got, tt.want)
			}
		})
	}
}

func TestNotifyStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "leaky body secret-token", http.StatusBadRequest)
	}))
	defer srv.Close()

	err := newTestClient(t, srv).Notify(context.Background(), notify.Message{Title: "t"})
	var se *StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusBadRequest {
		t.Fatalf("err = %v, want *StatusError 400", err)
	}
	for _, leak := range []string{srv.URL, "secret-token"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error contains %q: %v", leak, err)
		}
	}
}

func TestNotifyRateLimit(t *testing.T) {
	tests := []struct {
		header string
		want   time.Duration
	}{
		{"3", 3 * time.Second},
		{"1.5", 1500 * time.Millisecond},
		{"", 0},
		{"abc", 0},
		{"-1", 0},
	}
	for _, tt := range tests {
		t.Run(tt.header, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.header != "" {
					w.Header().Set("Retry-After", tt.header)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer srv.Close()

			err := newTestClient(t, srv).Notify(context.Background(), notify.Message{})
			var rl *RateLimitError
			if !errors.As(err, &rl) {
				t.Fatalf("err = %v, want *RateLimitError", err)
			}
			if rl.RetryAfter != tt.want {
				t.Errorf("RetryAfter = %v, want %v", rl.RetryAfter, tt.want)
			}
		})
	}
}

func TestNotifyConnectionErrorHidesURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	c := newTestClient(t, srv)
	serverURL := srv.URL
	srv.Close()

	err := c.Notify(context.Background(), notify.Message{})
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), serverURL) || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("error leaks URL: %v", err)
	}
}

func TestNotifyTimeoutHidesURL(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)

	c := newTestClient(t, srv, WithHTTPClient(&http.Client{Timeout: 50 * time.Millisecond}))
	err := c.Notify(context.Background(), notify.Message{})
	if err == nil {
		t.Fatal("want timeout error")
	}
	if strings.Contains(err.Error(), srv.URL) || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("error leaks URL: %v", err)
	}
}

func TestNotifyContextCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := newTestClient(t, srv).Notify(ctx, notify.Message{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if strings.Contains(err.Error(), srv.URL) {
		t.Errorf("error leaks URL: %v", err)
	}
}

func TestSeverityString(t *testing.T) {
	for s, want := range map[notify.Severity]string{
		notify.SeverityInfo: "info", notify.SeverityWarning: "warning",
		notify.SeverityCritical: "critical", notify.Severity(99): "unknown",
	} {
		if got := s.String(); got != want {
			t.Errorf("%d.String() = %q, want %q", s, got, want)
		}
	}
}

func TestNotifyDoesNotFollowRedirect(t *testing.T) {
	var followed bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed = true
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusPermanentRedirect)
	}))
	defer srv.Close()

	followAll := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return nil }}
	err := newTestClient(t, srv, WithHTTPClient(followAll)).Notify(context.Background(), notify.Message{Title: "t"})
	var se *StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusPermanentRedirect {
		t.Fatalf("err = %v, want *StatusError 308", err)
	}
	if followed {
		t.Error("redirect was followed")
	}
}

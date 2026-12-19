package journal

import (
	"strings"
	"testing"
)

func TestSanitize(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "hello", "hello"},
		{"tab kept", "a\tb", "a\tb"},
		{"newline", "a\nb", "a�b"},
		{"carriage return", "a\rb", "a�b"},
		{"escape", "\x1b[31mred", "�[31mred"},
		{"nul", "a\x00b", "a�b"},
		{"c1 control", "a\u009bb", "a�b"},
		{"bidi override", "a\u202eb", "a�b"},
		{"line separator", "a\u2028b", "a�b"},
		{"paragraph separator", "a\u2029b", "a�b"},
		{"invalid utf8", "a\xffb", "a�b"},
		{"non-ascii kept", "업데이트", "업데이트"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Sanitize(tt.in); got != tt.want {
				t.Errorf("Sanitize(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestValidHost(t *testing.T) {
	for _, h := range []string{"odyssey", "web-01.example.com", "A1"} {
		if got := ValidHost(h); got != h {
			t.Errorf("ValidHost(%q) = %q", h, got)
		}
	}
	for _, h := range []string{"", "-web", "web*01", "web 01", "a\nb", "web01\n@everyone", strings.Repeat("a", 254)} {
		if got := ValidHost(h); got != "" {
			t.Errorf("ValidHost(%q) = %q, want empty", h, got)
		}
	}
}

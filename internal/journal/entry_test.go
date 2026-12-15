package journal

import "testing"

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

package main

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

type fakeSeeker struct {
	errs  map[string]error
	calls []string
}

func (f *fakeSeeker) Seek(cursor string) error {
	f.calls = append(f.calls, cursor)
	return f.errs[cursor]
}

func TestSeek(t *testing.T) {
	errIO := errors.New("io")
	invalid := fmt.Errorf("%w: test", journal.ErrInvalidCursor)
	tests := []struct {
		name        string
		cursor      string
		errs        map[string]error
		wantCalls   []string
		wantResumed bool
		wantErr     error
	}{
		{"first start", "", nil, []string{""}, false, nil},
		{"resume", "c", nil, []string{"c"}, true, nil},
		{"invalid cursor", "c", map[string]error{"c": invalid}, []string{"c", ""}, false, nil},
		{"other error", "c", map[string]error{"c": errIO}, []string{"c"}, false, errIO},
		{"fallback fails", "c", map[string]error{"c": invalid, "": errIO}, []string{"c", ""}, false, errIO},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &fakeSeeker{errs: tt.errs}
			resumed, err := seek(s, tt.cursor, slog.New(slog.DiscardHandler))
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("seek() error = %v, want %v", err, tt.wantErr)
			}
			if resumed != tt.wantResumed {
				t.Errorf("seek() resumed = %v, want %v", resumed, tt.wantResumed)
			}
			if !slices.Equal(s.calls, tt.wantCalls) {
				t.Errorf("Seek calls = %q, want %q", s.calls, tt.wantCalls)
			}
		})
	}
}

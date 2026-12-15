package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		content *string
		want    string
		corrupt bool
	}{
		{name: "missing", content: nil, want: ""},
		{name: "plain", content: ptr("s=abc;i=1"), want: "s=abc;i=1"},
		{name: "trailing newline", content: ptr("s=abc;i=1\n"), want: "s=abc;i=1"},
		{name: "empty", content: ptr(""), want: ""},
		{name: "max length", content: ptr(strings.Repeat("a", 512)), want: strings.Repeat("a", 512)},
		{name: "too long", content: ptr(strings.Repeat("a", 513)), corrupt: true},
		{name: "control char", content: ptr("s=a\x00b"), corrupt: true},
		{name: "inner newline", content: ptr("a\nb"), corrupt: true},
		{name: "non-ascii", content: ptr("s=é"), corrupt: true},
		{name: "two newlines", content: ptr("a\n\n"), corrupt: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.content != nil {
				if err := os.WriteFile(filepath.Join(dir, "cursor"), []byte(*tt.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s, err := NewFileStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.Load()
			if tt.corrupt {
				if !errors.Is(err, ErrCorrupt) {
					t.Fatalf("Load() error = %v, want ErrCorrupt", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("Load() = %q, %v; want %q, nil", got, err, tt.want)
			}
		})
	}
}

func TestSave(t *testing.T) {
	tests := []struct {
		name    string
		cursor  string
		corrupt bool
	}{
		{name: "valid", cursor: "s=abc;i=1;b=2"},
		{name: "too long", cursor: strings.Repeat("a", 513), corrupt: true},
		{name: "newline", cursor: "a\nb", corrupt: true},
		{name: "non-ascii", cursor: "é", corrupt: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := NewFileStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			err = s.Save(tt.cursor)
			if tt.corrupt {
				if !errors.Is(err, ErrCorrupt) {
					t.Fatalf("Save() error = %v, want ErrCorrupt", err)
				}
				assertOnlyCursorFile(t, dir, false)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyCursorFile(t, dir, true)
			fi, err := os.Stat(filepath.Join(dir, "cursor"))
			if err != nil {
				t.Fatal(err)
			}
			if perm := fi.Mode().Perm(); perm != 0o600 {
				t.Errorf("mode = %v, want 0600", perm)
			}
			if got, err := s.Load(); err != nil || got != tt.cursor {
				t.Errorf("Load() = %q, %v; want %q, nil", got, err, tt.cursor)
			}
		})
	}
}

func TestSaveOverwrites(t *testing.T) {
	s, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"first", "second"} {
		if err := s.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.Load(); err != nil || got != "second" {
		t.Errorf("Load() = %q, %v; want second, nil", got, err)
	}
}

func TestSaveFailureLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A directory at the target path makes the final rename fail.
	if err := os.Mkdir(filepath.Join(dir, "cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cursor", "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("abc"); err == nil {
		t.Fatal("Save() succeeded, want error")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "cursor" {
		t.Errorf("directory contains %v, want only cursor", entries)
	}
}

func TestNewFileStoreErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "missing"), file} {
		if _, err := NewFileStore(path); err == nil {
			t.Errorf("NewFileStore(%q) succeeded, want error", path)
		}
	}
}

func assertOnlyCursorFile(t *testing.T, dir string, wantCursor bool) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	if wantCursor {
		want = 1
	}
	if len(entries) != want {
		t.Errorf("directory contains %v, want %d file(s)", entries, want)
	}
}

func ptr(s string) *string { return &s }

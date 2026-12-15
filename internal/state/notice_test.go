package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadNoticeMissing(t *testing.T) {
	s, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadNotice(); err != nil || got != (Notice{}) {
		t.Errorf("LoadNotice() = %+v, %v; want zero, nil", got, err)
	}
}

func TestLoadNoticeCorrupt(t *testing.T) {
	tests := []struct{ name, content string }{
		{"empty", ""},
		{"not json", "garbage"},
		{"partial json", `{"fingerprint":"ab`},
		{"bad time", `{"fingerprint":"ab","time":"yesterday"}`},
		{"missing time", `{"fingerprint":"ab"}`},
		{"missing fingerprint", `{"time":"2026-12-15T09:00:00Z"}`},
		{"long fingerprint", `{"fingerprint":"` + strings.Repeat("a", 129) + `","time":"2026-12-15T09:00:00Z"}`},
		{"too large", strings.Repeat(" ", 1025)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "notice"), []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := NewFileStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := s.LoadNotice(); !errors.Is(err, ErrCorrupt) || got != (Notice{}) {
				t.Errorf("LoadNotice() = %+v, %v; want zero, ErrCorrupt", got, err)
			}
		})
	}
}

func TestSaveNotice(t *testing.T) {
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save("cursor"); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	for _, want := range []Notice{{Fingerprint: "first", Time: at}, {Fingerprint: "second", Time: at.Add(time.Hour)}, {}} {
		if err := s.SaveNotice(want); err != nil {
			t.Fatalf("SaveNotice(%+v): %v", want, err)
		}
		if got, err := s.LoadNotice(); err != nil || got != want {
			t.Errorf("LoadNotice() = %+v, %v; want %+v, nil", got, err, want)
		}
	}
	if got, err := s.Load(); err != nil || got != "cursor" {
		t.Errorf("Load() = %q, %v; want cursor, nil", got, err)
	}
	fi, err := os.Stat(filepath.Join(dir, "notice"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %v, want 0600", perm)
	}
}

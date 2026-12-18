package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadBackupMissing(t *testing.T) {
	s, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadBackup(); err != nil || got != (Backup{}) {
		t.Errorf("LoadBackup() = %+v, %v; want zero, nil", got, err)
	}
}

func TestLoadBackupCorrupt(t *testing.T) {
	tests := []struct{ name, content string }{
		{"empty", ""},
		{"not json", "garbage"},
		{"bad time", `{"since":"yesterday"}`},
		{"missing time", `{"snapshot":"50dd7c39"}`},
		{"stale without time", `{"stale":true}`},
		{"bad snapshot", `{"since":"2026-12-17T03:00:00Z","snapshot":"50DD7C39"}`},
		{"long snapshot", `{"since":"2026-12-17T03:00:00Z","snapshot":"` + strings.Repeat("a", 65) + `"}`},
		{"bad host", `{"since":"2026-12-17T03:00:00Z","host":"a b"}`},
		{"too large", strings.Repeat(" ", 1025)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "restic-backup"), []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := NewFileStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := s.LoadBackup(); !errors.Is(err, ErrCorrupt) || got != (Backup{}) {
				t.Errorf("LoadBackup() = %+v, %v; want zero, ErrCorrupt", got, err)
			}
		})
	}
}

func TestSaveBackup(t *testing.T) {
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	for _, want := range []Backup{
		{Since: at},
		{Since: at, Stale: true},
		{Since: at.Add(time.Hour), Snapshot: "50dd7c39", Host: "odyssey"},
	} {
		if err := s.SaveBackup(want); err != nil {
			t.Fatalf("SaveBackup(%+v): %v", want, err)
		}
		if got, err := s.LoadBackup(); err != nil || got != want {
			t.Errorf("LoadBackup() = %+v, %v; want %+v, nil", got, err, want)
		}
	}
	fi, err := os.Stat(filepath.Join(dir, "restic-backup"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %v, want 0600", perm)
	}
}

func TestSaveBackupRejectsInvalid(t *testing.T) {
	s, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBackup(Backup{Snapshot: "50dd7c39"}); !errors.Is(err, ErrCorrupt) {
		t.Errorf("SaveBackup = %v, want ErrCorrupt", err)
	}
}

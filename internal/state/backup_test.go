package state

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	unitA = "restic-home.service"
	unitB = "restic-db.service"
)

func TestLoadBackupsMissing(t *testing.T) {
	s, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadBackups([]string{unitA}); err != nil || len(got) != 0 {
		t.Errorf("LoadBackups() = %+v, %v; want none, nil", got, err)
	}
}

func TestLoadBackupsCorrupt(t *testing.T) {
	tests := []struct{ name, content string }{
		{"empty", ""},
		{"not json", "garbage"},
		{"bad time", `{"since":"yesterday"}`},
		{"missing time", `{"snapshot":"50dd7c39"}`},
		{"stale without time", `{"stale":true}`},
		{"bad snapshot", `{"since":"2026-12-17T03:00:00Z","snapshot":"50DD7C39"}`},
		{"long snapshot", `{"since":"2026-12-17T03:00:00Z","snapshot":"` + strings.Repeat("a", 65) + `"}`},
		{"bad host", `{"since":"2026-12-17T03:00:00Z","host":"a b"}`},
		{"bad unit record", `{"units":{"restic-db.service":{"snapshot":"50dd7c39"}}}`},
		{"units not an object", `{"units":[]}`},
		{"too large", strings.Repeat(" ", 1<<20+1)},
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
			if got, err := s.LoadBackups([]string{unitA}); !errors.Is(err, ErrCorrupt) || got != nil {
				t.Errorf("LoadBackups() = %+v, %v; want nil, ErrCorrupt", got, err)
			}
		})
	}
}

func TestLoadBackupsWithoutUnits(t *testing.T) {
	const content = `{"since":"2026-12-17T03:00:00Z","snapshot":"50dd7c39","host":"odyssey","stale":true}`
	at := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	unnamed := Backup{Since: at, Host: "odyssey", Stale: true}
	tests := []struct {
		name  string
		units []string
		want  map[string]Backup
	}{
		{"one unit", []string{unitA}, map[string]Backup{unitA: {Since: at, Snapshot: "50dd7c39", Host: "odyssey", Stale: true}}},
		{"several units", []string{unitA, unitB}, map[string]Backup{unitA: unnamed, unitB: unnamed}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "restic-backup"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := NewFileStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := s.LoadBackups(tt.units); err != nil || !maps.Equal(got, tt.want) {
				t.Errorf("LoadBackups(%q) = %+v, %v; want %+v, nil", tt.units, got, err, tt.want)
			}
		})
	}
}

func TestSaveBackups(t *testing.T) {
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	records := map[string]Backup{
		unitA: {Since: at.Add(time.Hour), Snapshot: "50dd7c39", Host: "odyssey"},
		unitB: {Since: at, Stale: true},
	}
	if err := s.SaveBackups(records); err != nil {
		t.Fatalf("SaveBackups: %v", err)
	}
	if got, err := s.LoadBackups([]string{unitA, unitB}); err != nil || !maps.Equal(got, records) {
		t.Errorf("LoadBackups() = %+v, %v; want %+v, nil", got, err, records)
	}
	want := map[string]Backup{unitB: records[unitB]}
	if got, err := s.LoadBackups([]string{unitB, "new.service"}); err != nil || !maps.Equal(got, want) {
		t.Errorf("LoadBackups() = %+v, %v; want only the requested unit with a record", got, err)
	}
	fi, err := os.Stat(filepath.Join(dir, "restic-backup"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %v, want 0600", perm)
	}
}

func TestSaveBackupsRejectsInvalid(t *testing.T) {
	s, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBackups(map[string]Backup{unitA: {Snapshot: "50dd7c39"}}); !errors.Is(err, ErrCorrupt) {
		t.Errorf("SaveBackups = %v, want ErrCorrupt", err)
	}
}

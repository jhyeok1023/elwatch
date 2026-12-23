package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

const (
	backupFile    = "restic-backup"
	maxBackupSize = 1 << 20
	maxSnapshotID = 64
)

// Backup records the newest restic backup of a unit that produced a snapshot.
// The zero Backup means that none is on record.
type Backup struct {
	// Since is when the newest snapshot was saved or, if Snapshot is empty,
	// when the agent began to watch backups. Staleness is measured from it.
	Since time.Time `json:"since"`
	// Snapshot is the short ID of the newest snapshot, or empty if none has
	// been seen.
	Snapshot string `json:"snapshot,omitempty"`
	// Host is the journal hostname of the newest backup, or empty if unknown.
	Host string `json:"host,omitempty"`
	// Stale reports that the missing backup since Since has been notified.
	Stale bool `json:"stale,omitempty"`
}

// storedBackups is the content of the backup file. Files written before
// backups were recorded per unit hold a single Backup instead of Units.
type storedBackups struct {
	Units map[string]Backup `json:"units"`
	Backup
}

// LoadBackups returns the stored backup record of each of units that has one.
// It returns an error wrapping ErrCorrupt if the stored content is invalid.
//
// A file from before backups were recorded per unit does not name the unit of
// its record. The record then applies to every unit, without its snapshot
// unless there is only one unit it can belong to.
func (s *FileStore) LoadBackups(units []string) (map[string]Backup, error) {
	f, err := os.Open(filepath.Join(s.dir, backupFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("state: load backups: %w", err)
	}
	defer f.Close()

	b, err := io.ReadAll(io.LimitReader(f, maxBackupSize+1))
	if err != nil {
		return nil, fmt.Errorf("state: load backups: %w", err)
	}
	if len(b) > maxBackupSize {
		return nil, fmt.Errorf("%w: backup records longer than %d bytes", ErrCorrupt, maxBackupSize)
	}
	var stored storedBackups
	if err := json.Unmarshal(b, &stored); err != nil {
		return nil, fmt.Errorf("%w: decode backup records: %w", ErrCorrupt, err)
	}
	records := make(map[string]Backup, len(units))
	if stored.Units == nil {
		r := stored.Backup
		if err := validateBackup(r); err != nil {
			return nil, err
		}
		if r == (Backup{}) {
			return nil, nil
		}
		if len(units) > 1 {
			r.Snapshot = ""
		}
		for _, u := range units {
			records[u] = r
		}
		return records, nil
	}
	if err := validateBackups(stored.Units); err != nil {
		return nil, err
	}
	for _, u := range units {
		if r, ok := stored.Units[u]; ok {
			records[u] = r
		}
	}
	return records, nil
}

// SaveBackups atomically replaces the stored backup records with records,
// which are keyed by unit name.
func (s *FileStore) SaveBackups(records map[string]Backup) error {
	if err := validateBackups(records); err != nil {
		return err
	}
	b, err := json.Marshal(struct {
		Units map[string]Backup `json:"units"`
	}{records})
	if err != nil {
		return fmt.Errorf("state: encode backup records: %w", err)
	}
	if err := s.writeFile(backupFile, b); err != nil {
		return fmt.Errorf("state: save backup records: %w", err)
	}
	return nil
}

func validateBackups(records map[string]Backup) error {
	for _, r := range records {
		if err := validateBackup(r); err != nil {
			return err
		}
	}
	return nil
}

func validateBackup(r Backup) error {
	if r.Since.IsZero() {
		if r != (Backup{}) {
			return fmt.Errorf("%w: backup record without time", ErrCorrupt)
		}
		return nil
	}
	if len(r.Snapshot) > maxSnapshotID || !isLowerHex(r.Snapshot) {
		return fmt.Errorf("%w: invalid snapshot ID", ErrCorrupt)
	}
	if r.Host != "" && journal.ValidHost(r.Host) == "" {
		return fmt.Errorf("%w: invalid host", ErrCorrupt)
	}
	return nil
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

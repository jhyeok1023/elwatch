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
	maxBackupSize = 1 << 10
	maxSnapshotID = 64
)

// Backup records the newest restic backup that produced a snapshot. The zero
// Backup means that none is on record.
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

// LoadBackup returns the stored backup record, or the zero Backup if none has
// been saved. It returns an error wrapping ErrCorrupt if the stored content is
// invalid.
func (s *FileStore) LoadBackup() (Backup, error) {
	f, err := os.Open(filepath.Join(s.dir, backupFile))
	if errors.Is(err, os.ErrNotExist) {
		return Backup{}, nil
	}
	if err != nil {
		return Backup{}, fmt.Errorf("state: load backup: %w", err)
	}
	defer f.Close()

	b, err := io.ReadAll(io.LimitReader(f, maxBackupSize+1))
	if err != nil {
		return Backup{}, fmt.Errorf("state: load backup: %w", err)
	}
	if len(b) > maxBackupSize {
		return Backup{}, fmt.Errorf("%w: backup record longer than %d bytes", ErrCorrupt, maxBackupSize)
	}
	var r Backup
	if err := json.Unmarshal(b, &r); err != nil {
		return Backup{}, fmt.Errorf("%w: decode backup record: %w", ErrCorrupt, err)
	}
	if err := validateBackup(r); err != nil {
		return Backup{}, err
	}
	return r, nil
}

// SaveBackup atomically replaces the stored backup record.
func (s *FileStore) SaveBackup(r Backup) error {
	if err := validateBackup(r); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("state: encode backup record: %w", err)
	}
	if err := s.writeFile(backupFile, b); err != nil {
		return fmt.Errorf("state: save backup record: %w", err)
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

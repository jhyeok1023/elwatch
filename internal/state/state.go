// Package state persists the agent's journal read position across restarts.
package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	cursorFile = "cursor"
	maxCursor  = 512
)

// ErrCorrupt reports that a stored or supplied cursor is not a valid journal
// cursor. Callers may discard the state and start fresh.
var ErrCorrupt = errors.New("state: invalid cursor")

// FileStore stores the journal cursor in a file inside a directory.
type FileStore struct {
	dir string
}

// NewFileStore returns a FileStore that keeps its state in dir. The directory
// must already exist.
func NewFileStore(dir string) (*FileStore, error) {
	fi, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("state: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("state: %q is not a directory", dir)
	}
	return &FileStore{dir: dir}, nil
}

// Load returns the stored cursor, or an empty string if none has been saved.
// It returns an error wrapping ErrCorrupt if the stored content is invalid.
func (s *FileStore) Load() (string, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, cursorFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("state: load cursor: %w", err)
	}
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	cursor := string(b)
	if err := validate(cursor); err != nil {
		return "", err
	}
	return cursor, nil
}

// Save atomically replaces the stored cursor.
func (s *FileStore) Save(cursor string) (err error) {
	if err := validate(cursor); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, cursorFile+".tmp-*")
	if err != nil {
		return fmt.Errorf("state: save cursor: %w", err)
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()

	if err = f.Chmod(0o600); err != nil {
		return fmt.Errorf("state: save cursor: %w", err)
	}
	if _, err = f.WriteString(cursor); err != nil {
		return fmt.Errorf("state: save cursor: %w", err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("state: save cursor: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("state: save cursor: %w", err)
	}
	if err = os.Rename(f.Name(), filepath.Join(s.dir, cursorFile)); err != nil {
		return fmt.Errorf("state: save cursor: %w", err)
	}
	if err = syncDir(s.dir); err != nil {
		return fmt.Errorf("state: save cursor: %w", err)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func validate(cursor string) error {
	if len(cursor) > maxCursor {
		return fmt.Errorf("%w: longer than %d bytes", ErrCorrupt, maxCursor)
	}
	for i := 0; i < len(cursor); i++ {
		if c := cursor[i]; c < 0x20 || c > 0x7e {
			return fmt.Errorf("%w: non-printable byte at offset %d", ErrCorrupt, i)
		}
	}
	return nil
}

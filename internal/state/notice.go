package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	noticeFile     = "notice"
	maxNoticeSize  = 1 << 10
	maxFingerprint = 128
)

// Notice records the last delivered security update notification. The zero
// Notice means that none is on record.
type Notice struct {
	// Fingerprint identifies the notified package list.
	Fingerprint string `json:"fingerprint"`
	// Time is when the notified dnf run ended.
	Time time.Time `json:"time"`
}

// LoadNotice returns the stored notice, or the zero Notice if none has been
// saved. It returns an error wrapping ErrCorrupt if the stored content is
// invalid.
func (s *FileStore) LoadNotice() (Notice, error) {
	f, err := os.Open(filepath.Join(s.dir, noticeFile))
	if errors.Is(err, os.ErrNotExist) {
		return Notice{}, nil
	}
	if err != nil {
		return Notice{}, fmt.Errorf("state: load notice: %w", err)
	}
	defer f.Close()

	b, err := io.ReadAll(io.LimitReader(f, maxNoticeSize+1))
	if err != nil {
		return Notice{}, fmt.Errorf("state: load notice: %w", err)
	}
	if len(b) > maxNoticeSize {
		return Notice{}, fmt.Errorf("%w: notice longer than %d bytes", ErrCorrupt, maxNoticeSize)
	}
	var n Notice
	if err := json.Unmarshal(b, &n); err != nil {
		return Notice{}, fmt.Errorf("%w: decode notice: %w", ErrCorrupt, err)
	}
	if err := validateNotice(n); err != nil {
		return Notice{}, err
	}
	return n, nil
}

// SaveNotice atomically replaces the stored notice. Saving the zero Notice
// clears the record.
func (s *FileStore) SaveNotice(n Notice) error {
	if err := validateNotice(n); err != nil {
		return err
	}
	b, err := json.Marshal(n)
	if err != nil {
		return fmt.Errorf("state: encode notice: %w", err)
	}
	if err := s.writeFile(noticeFile, b); err != nil {
		return fmt.Errorf("state: save notice: %w", err)
	}
	return nil
}

func validateNotice(n Notice) error {
	if len(n.Fingerprint) > maxFingerprint {
		return fmt.Errorf("%w: fingerprint longer than %d bytes", ErrCorrupt, maxFingerprint)
	}
	if (n.Fingerprint == "") != n.Time.IsZero() {
		return fmt.Errorf("%w: incomplete notice", ErrCorrupt)
	}
	return nil
}

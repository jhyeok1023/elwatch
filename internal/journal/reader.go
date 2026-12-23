package journal

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/coreos/go-systemd/v22/sdjournal"
)

// waitInterval bounds each blocking wait so that context cancellation is
// noticed promptly.
const waitInterval = time.Second

// ErrInvalidCursor is returned by Reader.Seek for a string that is not a
// journal cursor. Callers may seek with an empty cursor instead.
var ErrInvalidCursor = errors.New("journal: invalid cursor")

// Reader reads entries of selected systemd units from a journal directory.
//
// A Reader is not safe for concurrent use.
type Reader struct {
	j *sdjournal.Journal

	// tail is the cursor of the entry that seekEnd stopped at.
	tail string

	caughtUp     chan struct{}
	caughtUpOnce sync.Once
}

// Open opens the journal files under dir and restricts the returned entries to
// those logged by the given systemd units, such as "sshd.service". It fails if
// no journal file in dir can be read. The returned Reader is positioned at the
// head of the journal; call Seek before Next.
func Open(dir string, units []string) (*Reader, error) {
	if len(units) == 0 {
		return nil, errors.New("journal: no units given")
	}
	for _, u := range units {
		if err := validateUnit(u); err != nil {
			return nil, err
		}
	}

	j, err := sdjournal.NewJournalFromDir(dir)
	if err != nil {
		return nil, fmt.Errorf("journal: open %q: %w", dir, err)
	}
	// Matches on the same field are ORed by sd_journal.
	for _, u := range units {
		if err := j.AddMatch(sdjournal.SD_JOURNAL_FIELD_SYSTEMD_UNIT + "=" + u); err != nil {
			j.Close()
			return nil, fmt.Errorf("journal: add match for unit %q: %w", u, err)
		}
	}
	// sd_journal skips files it cannot open or map, so a permission or SELinux
	// denial would otherwise leave a Reader that silently returns nothing.
	usage, err := j.GetUsage()
	if err != nil {
		j.Close()
		return nil, fmt.Errorf("journal: get usage of %q: %w", dir, err)
	}
	if usage == 0 {
		j.Close()
		return nil, fmt.Errorf("journal: no readable journal files in %q", dir)
	}
	return &Reader{j: j, caughtUp: make(chan struct{})}, nil
}

func validateUnit(u string) error {
	if u == "" {
		return errors.New("journal: empty unit name")
	}
	for _, r := range u {
		if r == '=' || unicode.IsControl(r) {
			return fmt.Errorf("journal: invalid unit name %q", u)
		}
	}
	return nil
}

// Seek positions the reader so that the next call to Next returns the first
// entry that has not been processed yet.
//
// With an empty cursor, only entries written after Seek returns are
// delivered. With a non-empty cursor, delivery resumes with the entry after
// the one the cursor refers to; that entry itself is not returned again. If
// the cursor entry no longer exists, for example because it was rotated away,
// delivery resumes with the first entry that follows the cursor position in
// journal order, so no newer entry is skipped. A malformed cursor yields an
// error wrapping ErrInvalidCursor.
func (r *Reader) Seek(cursor string) error {
	if cursor == "" {
		return r.seekEnd()
	}

	if err := r.j.SeekCursor(cursor); err != nil {
		if errors.Is(err, syscall.EINVAL) {
			return fmt.Errorf("%w: %w", ErrInvalidCursor, err)
		}
		return fmt.Errorf("journal: seek to cursor: %w", err)
	}
	n, err := r.j.Next()
	if err != nil {
		return fmt.Errorf("journal: step to cursor: %w", err)
	}
	if n == 0 {
		return nil
	}
	err = r.j.TestCursor(cursor)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sdjournal.ErrNoTestCursor) {
		return fmt.Errorf("journal: test cursor: %w", err)
	}
	// The cursor entry is gone, so the entry we landed on is unprocessed.
	// Step back so that Next returns it.
	if _, err := r.stepBack(); err != nil {
		return fmt.Errorf("journal: step back from cursor: %w", err)
	}
	return nil
}

// seekEnd positions the reader before any future entry. sd_journal requires
// Previous after SeekTail for the next Next to return new entries only.
func (r *Reader) seekEnd() error {
	if err := r.j.SeekTail(); err != nil {
		return fmt.Errorf("journal: seek to tail: %w", err)
	}
	onEntry, err := r.stepBack()
	if err != nil {
		return fmt.Errorf("journal: step back from tail: %w", err)
	}
	r.tail = ""
	if !onEntry {
		return nil
	}
	if r.tail, err = r.j.GetCursor(); err != nil {
		return fmt.Errorf("journal: get cursor of tail: %w", err)
	}
	return nil
}

// Tail returns the cursor of the last matching entry that existed when Seek was
// called with an empty cursor. Seeking to it later resumes at the same place.
// It is empty if there was no such entry.
func (r *Reader) Tail() string { return r.tail }

// stepBack moves to the previous matching entry, or to the head of the journal
// if there is none, and reports whether there was one. Previous alone does not
// move in that case, and the next entry would be skipped.
func (r *Reader) stepBack() (onEntry bool, err error) {
	n, err := r.j.Previous()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, r.j.SeekHead()
	}
	return true, nil
}

// Next returns the next matching entry. It blocks until an entry is available
// or ctx is done, in which case it returns an error wrapping ctx.Err().
//
// The entry's fields come from the journal and must be treated as untrusted.
func (r *Reader) Next(ctx context.Context) (Entry, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Entry{}, fmt.Errorf("journal: next: %w", err)
		}
		n, err := r.j.Next()
		if err != nil {
			return Entry{}, fmt.Errorf("journal: next: %w", err)
		}
		if n > 0 {
			return r.entry()
		}
		r.caughtUpOnce.Do(func() { close(r.caughtUp) })
		if rc := r.j.Wait(waitInterval); rc < 0 {
			return Entry{}, fmt.Errorf("journal: wait: %w", syscall.Errno(-rc))
		}
	}
}

// CaughtUp returns a channel that is closed the first time Next finds no
// entry left and is about to wait for new ones.
func (r *Reader) CaughtUp() <-chan struct{} { return r.caughtUp }

func (r *Reader) entry() (Entry, error) {
	e, err := r.j.GetEntry()
	if err != nil {
		return Entry{}, fmt.Errorf("journal: read entry: %w", err)
	}
	fields := make(map[string]string, len(e.Fields))
	for k, v := range e.Fields {
		fields[k] = v
	}
	return Entry{
		Fields:   fields,
		Realtime: time.UnixMicro(int64(e.RealtimeTimestamp)),
		Cursor:   e.Cursor,
	}, nil
}

// Close releases the journal. The Reader must not be used afterwards.
func (r *Reader) Close() error {
	if err := r.j.Close(); err != nil {
		return fmt.Errorf("journal: close: %w", err)
	}
	return nil
}

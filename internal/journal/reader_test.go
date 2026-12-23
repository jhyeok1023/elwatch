package journal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-systemd/v22/sdjournal"
)

const journalRemote = "/usr/lib/systemd/systemd-journal-remote"

var (
	bootID    = "0123456789abcdef0123456789abcdef"
	machineID = "fedcba9876543210fedcba9876543210"
)

type exportEntry struct {
	unit, message string
}

// writeJournal builds a journal file in a new directory from entries using
// systemd-journal-remote and returns the directory.
func writeJournal(t *testing.T, entries []exportEntry) string {
	t.Helper()
	dir := t.TempDir()
	writeJournalFile(t, dir, "test.journal", 0, entries)
	return dir
}

// writeJournalFile adds a journal file to dir. The entries are numbered from
// first, which also determines their timestamps.
func writeJournalFile(t *testing.T, dir, name string, first int, entries []exportEntry) {
	t.Helper()
	if _, err := os.Stat(journalRemote); err != nil {
		t.Skipf("%s not available: %v", journalRemote, err)
	}

	var in bytes.Buffer
	for n, e := range entries {
		i := first + n
		ts := 1700000000000000 + int64(i)*1000000
		fmt.Fprintf(&in, "__CURSOR=s=%s;i=%x;b=%s;m=%x;t=%x;x=%x\n", machineID, i+1, bootID, ts, ts, i+1)
		fmt.Fprintf(&in, "__REALTIME_TIMESTAMP=%d\n__MONOTONIC_TIMESTAMP=%d\n", ts, ts)
		fmt.Fprintf(&in, "_BOOT_ID=%s\n_MACHINE_ID=%s\n", bootID, machineID)
		fmt.Fprintf(&in, "_SYSTEMD_UNIT=%s\nMESSAGE=%s\n\n", e.unit, e.message)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, journalRemote, "-o", filepath.Join(dir, name), "-")
	cmd.Stdin = &in
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("systemd-journal-remote: %v\n%s", err, out)
	}
}

func testEntries() []exportEntry {
	return []exportEntry{
		{"sshd.service", "m0"},
		{"cron.service", "other"},
		{"init.scope", "m1"},
		{"sshd.service", "m2"},
		{"sshd.service", "m3"},
	}
}

func openTestReader(t *testing.T, dir string) *Reader {
	t.Helper()
	r, err := Open(dir, []string{"sshd.service", "init.scope"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func readMessages(t *testing.T, r *Reader, n int) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var got []string
	for range n {
		e, err := r.Next(ctx)
		if err != nil {
			t.Fatalf("Next() after %v: %v", got, err)
		}
		got = append(got, e.Fields["MESSAGE"])
	}
	return got
}

func TestOpenValidation(t *testing.T) {
	tests := []struct {
		name  string
		units []string
	}{
		{"no units", nil},
		{"empty unit", []string{""}},
		{"equals sign", []string{"a=b"}},
		{"newline", []string{"a\nb"}},
		{"nul", []string{"a\x00b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Open(t.TempDir(), tt.units); err == nil {
				t.Error("Open() succeeded, want error")
			}
		})
	}
}

func TestReaderFiltersUnits(t *testing.T) {
	r := openTestReader(t, writeJournal(t, testEntries()))
	if err := r.j.SeekHead(); err != nil {
		t.Fatal(err)
	}
	got := readMessages(t, r, 4)
	if want := []string{"m0", "m1", "m2", "m3"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("messages = %v, want %v", got, want)
	}
}

func TestReaderEntryConversion(t *testing.T) {
	r := openTestReader(t, writeJournal(t, testEntries()))
	if err := r.j.SeekHead(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e, err := r.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if e.Fields["_SYSTEMD_UNIT"] != "sshd.service" || e.Fields["MESSAGE"] != "m0" {
		t.Errorf("Fields = %v", e.Fields)
	}
	if want := time.UnixMicro(1700000000000000); !e.Realtime.Equal(want) {
		t.Errorf("Realtime = %v, want %v", e.Realtime, want)
	}
	if !strings.HasPrefix(e.Cursor, "s=") {
		t.Errorf("Cursor = %q", e.Cursor)
	}
}

func TestSeekCursorResumesAfterCursorEntry(t *testing.T) {
	dir := writeJournal(t, testEntries())
	r := openTestReader(t, dir)
	if err := r.j.SeekHead(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cursor string
	for range 2 {
		e, err := r.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		cursor = e.Cursor
	}

	r2 := openTestReader(t, dir)
	if err := r2.Seek(cursor); err != nil {
		t.Fatal(err)
	}
	got := readMessages(t, r2, 2)
	if want := "m2,m3"; strings.Join(got, ",") != want {
		t.Errorf("messages = %v, want %s", got, want)
	}
}

func TestSeekCursorOfLastEntryYieldsNothing(t *testing.T) {
	dir := writeJournal(t, testEntries())
	r := openTestReader(t, dir)
	if err := r.j.SeekTail(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.j.Previous(); err != nil {
		t.Fatal(err)
	}
	e, err := r.entry()
	if err != nil {
		t.Fatal(err)
	}

	r2 := openTestReader(t, dir)
	if err := r2.Seek(e.Cursor); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if got, err := r2.Next(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Next() = %v, %v; want deadline exceeded", got, err)
	}
}

func TestSeekEmptyCursorSkipsExistingEntries(t *testing.T) {
	r := openTestReader(t, writeJournal(t, testEntries()))
	if err := r.Seek(""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if got, err := r.Next(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Next() = %v, %v; want deadline exceeded", got, err)
	}
}

func TestSeekMissingCursorResumesAtFollowingEntry(t *testing.T) {
	tests := []struct {
		name string
		ts   int64
		want string
	}{
		{"between entries", 1700000002500000, "m2,m3"},
		{"before first entry", 1699999999000000, "m0,m1,m2,m3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := openTestReader(t, writeJournal(t, testEntries()))
			cursor := fmt.Sprintf("s=%s;i=99;b=%s;m=%x;t=%x;x=99", machineID, bootID, tt.ts, tt.ts)
			if err := r.Seek(cursor); err != nil {
				t.Fatal(err)
			}
			got := readMessages(t, r, strings.Count(tt.want, ",")+1)
			if strings.Join(got, ",") != tt.want {
				t.Errorf("messages = %v, want %s", got, tt.want)
			}
		})
	}
}

func TestSeekEmptyCursorWithoutMatchingEntries(t *testing.T) {
	dir := writeJournal(t, []exportEntry{{"cron.service", "other"}})
	r := openTestReader(t, dir)
	if err := r.Seek(""); err != nil {
		t.Fatal(err)
	}
	writeJournalFile(t, dir, "later.journal", 1, []exportEntry{{"sshd.service", "new"}})
	if got := readMessages(t, r, 1); got[0] != "new" {
		t.Errorf("messages = %v, want [new]", got)
	}
}

func TestTailResumesAtSamePlace(t *testing.T) {
	dir := writeJournal(t, testEntries())
	r := openTestReader(t, dir)
	if err := r.Seek(""); err != nil {
		t.Fatal(err)
	}
	if r.Tail() == "" {
		t.Fatal("Tail() is empty although the journal has matching entries")
	}
	writeJournalFile(t, dir, "later.journal", 5, []exportEntry{{"sshd.service", "new"}})

	restarted := openTestReader(t, dir)
	if err := restarted.Seek(r.Tail()); err != nil {
		t.Fatal(err)
	}
	if got := readMessages(t, restarted, 1); got[0] != "new" {
		t.Errorf("messages = %v, want [new]", got)
	}
}

func TestTailWithoutMatchingEntries(t *testing.T) {
	r := openTestReader(t, writeJournal(t, []exportEntry{{"cron.service", "other"}}))
	if err := r.Seek(""); err != nil {
		t.Fatal(err)
	}
	if got := r.Tail(); got != "" {
		t.Errorf("Tail() = %q, want empty", got)
	}
}

func TestSeekInvalidCursor(t *testing.T) {
	j, err := sdjournal.NewJournalFromDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &Reader{j: j}
	t.Cleanup(func() { r.Close() })

	for _, cursor := range []string{"garbage", "s=xyz;i=1", "i=1"} {
		if err := r.Seek(cursor); !errors.Is(err, ErrInvalidCursor) {
			t.Errorf("Seek(%q) = %v, want ErrInvalidCursor", cursor, err)
		}
	}
	if err := r.Seek(""); err != nil {
		t.Errorf("Seek(\"\") after invalid cursor: %v", err)
	}
}

func TestNextHonorsCancellation(t *testing.T) {
	r := openTestReader(t, writeJournal(t, testEntries()))
	if err := r.Seek(""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := r.Next(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Next() error = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("Next() took %v after cancel", d)
	}
}

func TestOpenFailsWithoutReadableFiles(t *testing.T) {
	if _, err := Open(t.TempDir(), []string{"sshd.service"}); err == nil {
		t.Fatal("Open() on an empty directory succeeded, want error")
	}
}

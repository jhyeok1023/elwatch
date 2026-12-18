package restic

import (
	"regexp"
	"strconv"
)

// The patterns match the plain-text output of restic 0.20.0 when it does not
// write to a terminal. Values are matched strictly, so a line that only looks
// similar is kept as an issue instead.
const (
	sizeRE     = `\d{1,15}(?:\.\d{1,3})? (?:B|KiB|MiB|GiB|TiB|PiB|EiB)`
	countRE    = `(\d{1,15})`
	durationRE = `\d{1,6}:\d{2}(?::\d{2})?`
)

var (
	snapshotRE = regexp.MustCompile(`\Asnapshot ([0-9a-f]{8,64}) saved\z`)
	filesRE    = regexp.MustCompile(`\AFiles: +` + countRE + ` new, +` + countRE + ` changed, +` + countRE + ` unmodified\z`)
	dirsRE     = regexp.MustCompile(`\ADirs: +` + countRE + ` new, +` + countRE + ` changed, +` + countRE + ` unmodified\z`)
	// restic pads sizes to five characters, as in "0 B   (0 B   stored)".
	addedRE     = regexp.MustCompile(`\AAdded to the repository: (` + sizeRE + `) +\((` + sizeRE + `) +stored\)\z`)
	processedRE = regexp.MustCompile(`\Aprocessed ` + countRE + ` files, (` + sizeRE + `) in (` + durationRE + `)\z`)

	// progressRE matches empty lines and the informational lines of backup and
	// check that carry nothing an alert needs.
	progressRE = regexp.MustCompile(`\A(?:` +
		`|no parent snapshot found, will read all files` +
		`|using parent snapshot [0-9a-f]{8,64}` +
		`|using temporary cache in \S+` +
		`|create exclusive lock for repository` +
		`|load indexes` +
		`|check all packs` +
		`|check snapshots, trees and blobs` +
		`|read all data` +
		`|\[` + durationRE + `\] +\d{1,3}\.\d{2}% +\d+ / \d+ (?:snapshots|packs)` +
		`|no errors were found` +
		`)\z`)
)

// incompleteLine is the warning restic 0.20.0 prints, before exiting with
// status 3, when a snapshot was saved without some unreadable source files.
const incompleteLine = "Warning: at least one source file could not be read"

// Counts are the numbers of new, changed and unmodified entries of a kind.
type Counts struct {
	New, Changed, Unmodified int
}

// Summary is the backup summary that restic prints at the end of a backup.
// Fields of lines that did not appear are zero.
type Summary struct {
	// Snapshot is the short ID of the saved snapshot.
	Snapshot string
	Files    Counts
	Dirs     Counts
	// Added and Stored are the data added to the repository before and after
	// compression, as formatted by restic.
	Added, Stored  string
	ProcessedFiles int
	ProcessedSize  string
	Duration       string
	// Incomplete reports that some source files could not be read. The
	// snapshot was saved without them.
	Incomplete bool
}

// parseLine records line in s if it belongs to the summary, and reports
// whether it did.
func (s *Summary) parseLine(line string) bool {
	if line == incompleteLine {
		s.Incomplete = true
		return true
	}
	if m := snapshotRE.FindStringSubmatch(line); m != nil {
		s.Snapshot = m[1]
		return true
	}
	if m := filesRE.FindStringSubmatch(line); m != nil {
		s.Files = parseCounts(m[1:])
		return true
	}
	if m := dirsRE.FindStringSubmatch(line); m != nil {
		s.Dirs = parseCounts(m[1:])
		return true
	}
	if m := addedRE.FindStringSubmatch(line); m != nil {
		s.Added, s.Stored = m[1], m[2]
		return true
	}
	if m := processedRE.FindStringSubmatch(line); m != nil {
		s.ProcessedFiles = atoi(m[1])
		s.ProcessedSize, s.Duration = m[2], m[3]
		return true
	}
	return false
}

func isProgress(line string) bool {
	return progressRE.MatchString(line)
}

func parseCounts(m []string) Counts {
	return Counts{New: atoi(m[0]), Changed: atoi(m[1]), Unmodified: atoi(m[2])}
}

// atoi converts a string that countRE has already limited to 15 digits, so it
// cannot fail or overflow.
func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

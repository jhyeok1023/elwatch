package secupdate

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ErrUnexpectedFormat is returned by ParsePackages when report lines neither
// contain the expected dnf transaction table nor are known to mean that there
// are no updates.
var ErrUnexpectedFormat = errors.New("secupdate: unexpected dnf output format")

const (
	updatesHeaderPrefix = "The following updates are available"
	summaryHeading      = "Transaction Summary"
)

var (
	nameRE    = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9._+-]*\z`)
	archRE    = regexp.MustCompile(`\A[a-z0-9_]+\z`)
	versionRE = regexp.MustCompile(`\A[A-Za-z0-9._+:~^-]+\z`)
	repoRE    = regexp.MustCompile(`\A[A-Za-z0-9._:@-]+\z`)
)

// harmlessLineREs match the lines dnf-automatic 4.20 prints on EL10 in runs
// that find no security updates. Date formats differ between English locales.
var harmlessLineREs = []*regexp.Regexp{
	regexp.MustCompile(`\A\s*\z`),
	regexp.MustCompile(`\ALast metadata expiration check: (?:[0-9]+ days?, )?[0-9]+:[0-9]{2}:[0-9]{2} ago(?: on [A-Za-z0-9 :.,+/-]+)?\.\z`),
	regexp.MustCompile(`\ANo security updates needed, but (?:1 update|[0-9]+ updates) available\z`),
	regexp.MustCompile(`\AWaiting for process with pid [0-9]+ to finish\.\z`),
	regexp.MustCompile(`\AFailed to set locale, defaulting to C(?:\.UTF-8)?\z`),
	// Printed on every run by the subscription-manager plugin on RHEL.
	regexp.MustCompile(`\AUpdating Subscription Management repositories\.\z`),
}

// Package is one row of the dnf transaction table in a report.
type Package struct {
	// Section is the table heading the row appears under, such as
	// "Upgrading" or "Installing dependencies".
	Section string
	Name    string
	Arch    string
	Version string
	Repo    string
}

// ParsePackages extracts the packages from the dnf transaction table in the
// lines of a Report. It returns no packages and no error only if every line is
// known to be printed by a run without updates. It returns an error wrapping
// ErrUnexpectedFormat if the table cannot be parsed, or if there is no English
// "updates are available" header and any line is not recognized, such as
// translated output or a dnf error. Callers should then fall back to the raw
// lines.
func ParsePackages(lines []string) ([]Package, error) {
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, updatesHeaderPrefix) {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil, checkHarmless(lines)
	}

	var (
		pkgs        []Package
		section     string
		inTable     bool
		pendingName string
	)
	for _, l := range lines[start:] {
		trimmed := strings.TrimSpace(l)
		fields := strings.Fields(l)
		switch {
		case trimmed == summaryHeading:
			if len(pkgs) == 0 || pendingName != "" {
				return nil, fmt.Errorf("%w: no complete package rows", ErrUnexpectedFormat)
			}
			return pkgs, nil
		case strings.Trim(trimmed, "=") == "":
			continue
		case !inTable:
			if len(fields) < 4 || fields[0] != "Package" {
				return nil, fmt.Errorf("%w: missing table header", ErrUnexpectedFormat)
			}
			inTable = true
		case strings.HasSuffix(trimmed, ":") && !strings.HasPrefix(l, " "):
			section = strings.TrimSuffix(trimmed, ":")
		case section == "":
			return nil, fmt.Errorf("%w: package row before any section", ErrUnexpectedFormat)
		case len(fields) == 1 && pendingName == "":
			// dnf wraps a name too long for its column onto a line of its own.
			pendingName = fields[0]
		default:
			if pendingName != "" {
				fields = append([]string{pendingName}, fields...)
				pendingName = ""
			}
			p, err := parseRow(section, fields)
			if err != nil {
				return nil, err
			}
			pkgs = append(pkgs, p)
		}
	}
	return nil, fmt.Errorf("%w: missing %q", ErrUnexpectedFormat, summaryHeading)
}

// checkHarmless returns an error wrapping ErrUnexpectedFormat for the first
// line that is not known to be printed by a run without updates. It names the
// line by number because dnf errors may quote repository URLs with credentials.
func checkHarmless(lines []string) error {
	for i, l := range lines {
		matches := func(re *regexp.Regexp) bool { return re.MatchString(l) }
		if !slices.ContainsFunc(harmlessLineREs, matches) {
			return fmt.Errorf("%w: unrecognized line %d of %d", ErrUnexpectedFormat, i+1, len(lines))
		}
	}
	return nil
}

// parseRow parses the fields of a table row: name, arch, version, repo and
// a size that may be one or two fields, such as "1.5 M". Errors leave out the
// row itself, which may be a dnf error that quotes a URL with credentials.
func parseRow(section string, f []string) (Package, error) {
	if len(f) < 5 || len(f) > 6 {
		return Package{}, fmt.Errorf("%w: row has %d fields", ErrUnexpectedFormat, len(f))
	}
	p := Package{Section: section, Name: f[0], Arch: f[1], Version: f[2], Repo: f[3]}
	switch {
	case !nameRE.MatchString(p.Name):
		return Package{}, fmt.Errorf("%w: invalid name in row", ErrUnexpectedFormat)
	case !archRE.MatchString(p.Arch):
		return Package{}, fmt.Errorf("%w: invalid arch in row", ErrUnexpectedFormat)
	case !versionRE.MatchString(p.Version):
		return Package{}, fmt.Errorf("%w: invalid version in row", ErrUnexpectedFormat)
	case !repoRE.MatchString(p.Repo):
		return Package{}, fmt.Errorf("%w: invalid repo in row", ErrUnexpectedFormat)
	}
	return p, nil
}

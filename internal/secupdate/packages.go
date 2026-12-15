package secupdate

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrUnexpectedFormat is returned by ParsePackages when report lines that
// announce updates do not form the expected dnf transaction table.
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
// lines of a Report. It returns no packages and no error if the lines do not
// announce available updates. It returns an error wrapping
// ErrUnexpectedFormat if they do but the table cannot be parsed, in which case
// callers should fall back to the raw lines.
func ParsePackages(lines []string) ([]Package, error) {
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, updatesHeaderPrefix) {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil, nil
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

// parseRow parses the fields of a table row: name, arch, version, repo and
// a size that may be one or two fields, such as "1.5 M".
func parseRow(section string, f []string) (Package, error) {
	if len(f) < 5 || len(f) > 6 {
		return Package{}, fmt.Errorf("%w: row has %d fields", ErrUnexpectedFormat, len(f))
	}
	p := Package{Section: section, Name: f[0], Arch: f[1], Version: f[2], Repo: f[3]}
	if !nameRE.MatchString(p.Name) || !archRE.MatchString(p.Arch) ||
		!versionRE.MatchString(p.Version) || !repoRE.MatchString(p.Repo) {
		return Package{}, fmt.Errorf("%w: invalid row %q", ErrUnexpectedFormat, strings.Join(f, " "))
	}
	return p, nil
}

package secupdate

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// rocky10Report is dnf-automatic-notifyonly output captured on Rocky Linux 10
// with upgrade_type = security, one journal MESSAGE per line.
var rocky10Report = []string{
	"Last metadata expiration check: 2:26:44 ago on Tue 15 Dec 2026 11:30:36 AM KST.",
	"The following updates are available on 'odyssey':",
	"================================================================================",
	" Package                 Arch      Version                      Repo       Size",
	"================================================================================",
	"Installing:",
	" kernel                  x86_64    6.12.0-264.25.1.el10_3       baseos    1.5 M",
	"Upgrading:",
	" kernel-tools            x86_64    6.12.0-264.25.1.el10_3       baseos    2.1 M",
	" kernel-tools-libs       x86_64    6.12.0-264.25.1.el10_3       baseos    1.5 M",
	"Installing dependencies:",
	" kernel-core             x86_64    6.12.0-264.25.1.el10_3       baseos     19 M",
	" kernel-modules          x86_64    6.12.0-264.25.1.el10_3       baseos     42 M",
	" kernel-modules-core     x86_64    6.12.0-264.25.1.el10_3       baseos     30 M",
	"Installing weak dependencies:",
	" kernel-modules-extra    x86_64    6.12.0-264.25.1.el10_3       baseos    3.0 M",
	"Transaction Summary",
	"================================================================================",
	"Install  5 Packages",
	"Upgrade  2 Packages",
}

func TestParsePackagesRocky10(t *testing.T) {
	got, err := ParsePackages(rocky10Report)
	if err != nil {
		t.Fatalf("ParsePackages: %v", err)
	}
	const v = "6.12.0-264.25.1.el10_3"
	want := []Package{
		{"Installing", "kernel", "x86_64", v, "baseos"},
		{"Upgrading", "kernel-tools", "x86_64", v, "baseos"},
		{"Upgrading", "kernel-tools-libs", "x86_64", v, "baseos"},
		{"Installing dependencies", "kernel-core", "x86_64", v, "baseos"},
		{"Installing dependencies", "kernel-modules", "x86_64", v, "baseos"},
		{"Installing dependencies", "kernel-modules-core", "x86_64", v, "baseos"},
		{"Installing weak dependencies", "kernel-modules-extra", "x86_64", v, "baseos"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParsePackages =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParsePackagesWrappedName(t *testing.T) {
	lines := []string{
		"The following updates are available on 'h':",
		" Package      Arch    Version     Repo      Size",
		"Upgrading:",
		" python3-a-very-long-package-name-that-wraps",
		"              noarch  1.2-3.el10  appstream  10 k",
		"Transaction Summary",
	}
	got, err := ParsePackages(lines)
	if err != nil {
		t.Fatalf("ParsePackages: %v", err)
	}
	want := []Package{{"Upgrading", "python3-a-very-long-package-name-that-wraps", "noarch", "1.2-3.el10", "appstream"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParsePackages = %+v, want %+v", got, want)
	}
}

func TestParsePackagesNoUpdates(t *testing.T) {
	for _, lines := range [][]string{nil, {"Last metadata expiration check: 0:01:00 ago."}} {
		got, err := ParsePackages(lines)
		if got != nil || err != nil {
			t.Errorf("ParsePackages(%q) = %v, %v; want nil, nil", lines, got, err)
		}
	}
}

func TestParsePackagesUnexpectedFormat(t *testing.T) {
	head := rocky10Report[:6]
	tests := []struct {
		name  string
		lines []string
	}{
		{"no summary", rocky10Report[:len(rocky10Report)-4]},
		{"no header", []string{rocky10Report[1], "Upgrading:", " a x86_64 1 baseos 1 k", "Transaction Summary"}},
		{"row before section", []string{rocky10Report[1], rocky10Report[3], " a x86_64 1 baseos 1 k", "Transaction Summary"}},
		{"no rows", append(slices.Clone(head), "Transaction Summary")},
		{"short row", append(slices.Clone(head), " a x86_64 1", "Transaction Summary")},
		{"bad name", append(slices.Clone(head), " *evil* x86_64 1 baseos 1 k", "Transaction Summary")},
		{"bad version", append(slices.Clone(head), " a x86_64 1;rm baseos 1 k", "Transaction Summary")},
		{"dangling wrapped name", append(slices.Clone(head), " a-long-name", "Transaction Summary")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParsePackages(tt.lines)
			if got != nil || !errors.Is(err, ErrUnexpectedFormat) {
				t.Errorf("ParsePackages = %v, %v; want nil, ErrUnexpectedFormat", got, err)
			}
		})
	}
}

func TestParsePackagesIgnoresSurroundingLines(t *testing.T) {
	lines := append([]string{"noise before"}, rocky10Report...)
	lines = append(lines, strings.Repeat("x", 10))
	got, err := ParsePackages(lines)
	if err != nil || len(got) != 7 {
		t.Errorf("ParsePackages = %d packages, %v; want 7, nil", len(got), err)
	}
}

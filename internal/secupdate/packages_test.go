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
	tests := []struct {
		name  string
		lines []string
	}{
		{"no lines", nil},
		{"blank lines", []string{"", "  "}},
		{"metadata check without date", []string{"Last metadata expiration check: 0:01:00 ago."}},
		{"metadata check en_US", []string{rocky10Report[0]}},
		{"metadata check C", []string{"Last metadata expiration check: 0:00:18 ago on Tue Dec 15 07:59:09 2026."}},
		{"metadata check days old", []string{"Last metadata expiration check: 1 day, 2:26:44 ago on Tue Dec 15 07:59:09 2026."}},
		{"one other update", []string{"No security updates needed, but 1 update available"}},
		{"other updates", []string{"No security updates needed, but 12 updates available"}},
		{"lock wait", []string{"Waiting for process with pid 278 to finish."}},
		{"missing locale", []string{"Failed to set locale, defaulting to C.UTF-8"}},
		{"subscription-manager", []string{"Updating Subscription Management repositories."}},
		{"all together", []string{
			"Updating Subscription Management repositories.",
			"Waiting for process with pid 278 to finish.",
			rocky10Report[0],
			"No security updates needed, but 2 updates available",
			"",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParsePackages(tt.lines)
			if got != nil || err != nil {
				t.Errorf("ParsePackages(%q) = %v, %v; want nil, nil", tt.lines, got, err)
			}
		})
	}
}

func TestParsePackagesUnrecognizedWithoutHeader(t *testing.T) {
	withHeader := func(header string) []string {
		lines := slices.Clone(rocky10Report)
		lines[1] = header
		return lines
	}
	const repoError = "Error: Failed to download metadata for repo 'baseos': Cannot download repomd.xml: Cannot download repodata/repomd.xml: All mirrors were tried"
	tests := []struct {
		name  string
		lines []string
	}{
		{"korean header", withHeader("다음 최신화가 'odyssey'에서 사용 할 수 있습니다:")},
		{"korean metadata check", []string{"마지막 메타자료 만료확인(0:00:18 이전): 2026년 12월 15일 (화) 오전 07시 59분 09초."}},
		{"downloaded header", withHeader("The following updates were downloaded on 'odyssey':")},
		{"applied header", withHeader("The following updates have been applied on 'odyssey':")},
		{"repo error", []string{repoError}},
		{"harmless then unknown", []string{rocky10Report[0], "Ignoring repositories: baseos"}},
		{"unknown then harmless", []string{repoError, rocky10Report[0]}},
		{"text after harmless line", []string{"No security updates needed, but 2 updates available, see log"}},
		{"text before harmless line", []string{"x " + rocky10Report[0]}},
		{"unregistered system", []string{
			"Updating Subscription Management repositories.",
			"Unable to read consumer identity",
		}},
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

func TestParsePackagesErrorOmitsRow(t *testing.T) {
	rows := []string{
		" a x86_64 1 https://repo.example/x?token=SECRET 5 k",
		" a x86_64 https://user:SECRET@repo.example/x baseos 5 k",
		" a https://user:SECRET@repo.example/x 1 baseos 5 k",
		" Curl error for https://repo.example/x?token=SECRET (IP: 192.0.2.1)",
		" https://user:SECRET@repo.example/x x86_64 1 baseos 5 k",
	}
	for _, row := range rows {
		_, err := ParsePackages(append(slices.Clone(rocky10Report[:6]), row, "Transaction Summary"))
		if !errors.Is(err, ErrUnexpectedFormat) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("ParsePackages(%q) error = %v, want ErrUnexpectedFormat without the row", row, err)
		}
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

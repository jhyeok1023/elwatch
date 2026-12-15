package secupdate

import "testing"

func TestFingerprint(t *testing.T) {
	a := Package{Section: "Upgrading", Name: "openssl", Arch: "x86_64", Version: "1:3.5.1-4.el10", Repo: "baseos"}
	b := Package{Section: "Upgrading", Name: "kernel", Arch: "x86_64", Version: "6.12.0-1.el10", Repo: "baseos"}
	newVersion, newArch, newName, otherRepo := a, a, a, a
	newVersion.Version = "1:3.5.1-5.el10"
	newArch.Arch = "i686"
	newName.Name = "openssl-libs"
	otherRepo.Repo = "mirror"

	base := Fingerprint([]Package{a, b})
	tests := []struct {
		name string
		pkgs []Package
		same bool
	}{
		{"reordered", []Package{b, a}, true},
		{"other repo", []Package{otherRepo, b}, true},
		{"new version", []Package{newVersion, b}, false},
		{"new arch", []Package{newArch, b}, false},
		{"new name", []Package{newName, b}, false},
		{"package added", []Package{a, b, newName}, false},
		{"package removed", []Package{a}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Fingerprint(tt.pkgs) == base; got != tt.same {
				t.Errorf("fingerprints equal = %v, want %v", got, tt.same)
			}
		})
	}
}

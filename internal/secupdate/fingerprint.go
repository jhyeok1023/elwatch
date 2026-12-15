package secupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// Fingerprint returns a fixed-length digest of the names, architectures and
// versions in pkgs. It does not depend on their order.
func Fingerprint(pkgs []Package) string {
	rows := make([]string, len(pkgs))
	for i, p := range pkgs {
		rows[i] = strings.Join([]string{p.Name, p.Arch, p.Version}, " ")
	}
	slices.Sort(rows)
	sum := sha256.Sum256([]byte(strings.Join(rows, "\n")))
	return hex.EncodeToString(sum[:])
}

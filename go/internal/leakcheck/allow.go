package leakcheck

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
)

//go:embed allowlist.txt
var allowlist string

// DefaultAllow is the reviewed allowlist committed next to this package.
func DefaultAllow() *Allow { return ParseAllow(allowlist) }

// ReportPathAllowed reports whether a report quoting real text may be written
// at path: only inside the checkout's gitignored tmp/ directory or the system
// temp directory. A "tmp" component elsewhere (a checkout that itself lives
// under some tmp/) does not count.
func ReportPathAllowed(path, repoRoot string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for _, dir := range []string{filepath.Join(repoRoot, "tmp"), os.TempDir()} {
		d, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		if strings.HasPrefix(abs, d+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

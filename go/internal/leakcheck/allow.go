package leakcheck

import _ "embed"

//go:embed allowlist.txt
var allowlist string

// DefaultAllow is the reviewed allowlist committed next to this package.
func DefaultAllow() *Allow { return ParseAllow(allowlist) }

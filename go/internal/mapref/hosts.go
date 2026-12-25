package mapref

import (
	"sort"
	"strings"
)

// hostFormats is the room format a new session starts with, by the host of the
// MUD server it plays. It is only a DEFAULT: a session that already stores a
// reference keeps it (see DefaultFormatForHost's callers), and the player can
// change it on the Sessions tab at any time.
//
// Keys are normalized host names (NormalizeHost). Adding a server is one line
// here; the settings UI and the first-run wizard read this table through
// GET /api/mapper-profiles (each builtin entry's `hosts`), so nothing else needs
// to change.
//
// rmud.org is deliberately ABSENT: a session with no stored reference already
// uses RMUD's format (DefaultDetectorKey), and the RMUD preset pins it itself.
// Listing it here would change what an RMUD session stores today.
var hostFormats = map[string]string{
	"alteraeon.com": BuiltinRef("alter-aeon"),
}

// NormalizeHost reduces a host as typed to the form hostFormats is keyed by:
// trimmed, lower case, without a trailing dot or a leading "www.".
func NormalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(h, ".")
	return strings.TrimPrefix(h, "www.")
}

// DefaultFormatForHost returns the canonical room format reference a new
// session for host should start with, or "" when the host has no entry (the
// session then keeps the default, stored as NULL).
func DefaultFormatForHost(host string) string {
	return hostFormats[NormalizeHost(host)]
}

// HostsForFormat lists, sorted, the normalized hosts whose sessions default to
// the format ref. It is nil for a format no host defaults to.
func HostsForFormat(ref string) []string {
	var hosts []string
	for host, format := range hostFormats {
		if format == ref {
			hosts = append(hosts, host)
		}
	}
	sort.Strings(hosts)
	return hosts
}

// HostFormatRefs lists, sorted and without duplicates, every format reference
// the host table names (for a test that each one is a registered detector).
func HostFormatRefs() []string {
	seen := map[string]bool{}
	var refs []string
	for _, format := range hostFormats {
		if !seen[format] {
			seen[format] = true
			refs = append(refs, format)
		}
	}
	sort.Strings(refs)
	return refs
}

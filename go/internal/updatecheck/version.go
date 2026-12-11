package updatecheck

import (
	"regexp"
	"strconv"
	"strings"
)

// semver is the release core MAJOR.MINOR.PATCH.
type semver [3]int

func (v semver) compare(o semver) int {
	for i := range v {
		if v[i] != o[i] {
			if v[i] < o[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// parseCore reads a leading [v]MAJOR.MINOR.PATCH and returns the rest.
func parseCore(s string) (semver, string, bool) {
	s = strings.TrimPrefix(s, "v")
	var v semver
	for i := range v {
		end := 0
		for end < len(s) && s[end] >= '0' && s[end] <= '9' {
			end++
		}
		if end == 0 || end > 9 {
			return semver{}, "", false
		}
		n, err := strconv.Atoi(s[:end])
		if err != nil {
			return semver{}, "", false
		}
		v[i] = n
		s = s[end:]
		if i < 2 {
			if !strings.HasPrefix(s, ".") {
				return semver{}, "", false
			}
			s = s[1:]
		}
	}
	return v, s, true
}

// ParseRelease accepts only a stable release tag: vMAJOR.MINOR.PATCH (the v is
// optional), with no pre-release or build suffix.
func ParseRelease(tag string) (semver, bool) {
	v, rest, ok := parseCore(tag)
	if !ok || rest != "" {
		return semver{}, false
	}
	return v, true
}

// gitDescribeSuffix is what `git describe --tags --dirty` appends to the tag:
// commits since it and the abbreviated hash, and/or -dirty.
var gitDescribeSuffix = regexp.MustCompile(`^(-[0-9]+-g[0-9a-f]{4,40})?(-dirty)?$`)

// preReleaseSuffix is a SemVer pre-release (-rc.1, -beta), optionally followed
// by git describe's suffix.
var preReleaseSuffix = regexp.MustCompile(`^-[0-9A-Za-z][0-9A-Za-z.]*(-[0-9]+-g[0-9a-f]{4,40})?(-dirty)?$`)

// Comparable reports whether current is a version the check can compare
// against: a release tag, possibly with git describe's or a pre-release
// suffix. Development builds ("dev", a bare commit hash) are not.
func Comparable(current string) bool {
	_, _, ok := currentBase(current)
	return ok
}

// currentBase returns the release core current is built from and whether it
// is a pre-release of that core (older than the core itself).
func currentBase(current string) (semver, bool, bool) {
	v, rest, ok := parseCore(strings.TrimSpace(current))
	if !ok {
		return semver{}, false, false
	}
	if gitDescribeSuffix.MatchString(rest) {
		return v, false, true
	}
	if preReleaseSuffix.MatchString(rest) {
		return v, true, true
	}
	return semver{}, false, false
}

// IsNewer reports whether the stable release tag latest is newer than the
// running version current.
//
// A build some commits after a tag (v0.3.0-12-gabc, also -dirty) is still
// that release as far as users are concerned: it is offered v0.3.1 and later,
// never v0.3.0 itself. A pre-release (v0.4.0-rc.1) is offered v0.4.0. A
// development build with no tag ("dev", a bare hash) is never offered
// anything: there is nothing to compare.
func IsNewer(current, latest string) bool {
	l, ok := ParseRelease(latest)
	if !ok {
		return false
	}
	c, pre, ok := currentBase(current)
	if !ok {
		return false
	}
	cmp := l.compare(c)
	return cmp > 0 || (pre && cmp == 0)
}

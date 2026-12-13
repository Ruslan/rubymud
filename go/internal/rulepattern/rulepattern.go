// Package rulepattern holds the two authoring syntaxes of pattern rules
// (triggers, highlights, substitutions and gags) and turns the simple one into
// the Go regexp template the VM already matches with.
//
// A rule keeps its pattern exactly as written plus its syntax:
//
//	regex   - a Go regexp template (the only syntax before 2026-12)
//	pattern - the simple MUD-client syntax: %1 hits %2
//
// Both end up as a regexp template whose $name tokens the VM expands, quoted,
// when it compiles its matchers (vm/pattern_matcher.go).
package rulepattern

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const (
	// Regex is a Go regexp template.
	Regex = "regex"
	// Pattern is the simple syntax compiled by Compile.
	Pattern = "pattern"
)

// Normalize maps a stored or requested syntax to its canonical value. An empty
// value means regex: rules made before the syntax existed, and API clients that
// do not send it, are regexps.
func Normalize(syntax string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(syntax)) {
	case "", Regex:
		return Regex, nil
	case Pattern:
		return Pattern, nil
	}
	return "", fmt.Errorf("unknown pattern syntax %q (want %q or %q)", syntax, Pattern, Regex)
}

// Compiled is a simple pattern translated to a regexp template.
type Compiled struct {
	// Regex is the regexp template. $name variable tokens are kept for the VM.
	Regex string
	// Groups[i] is the %N that capture group i+1 binds. Nil when group i+1 is
	// simply %(i+1) for every group, so the regexp captures need no remapping.
	Groups []int
}

const (
	lazyAny   = `(.*?)`
	greedyAny = `(.*)`
	digits    = `([0-9]+)`
	word      = `([\p{L}\p{N}_]+)`
)

// Compile translates a simple pattern into a regexp template.
//
//	^ at the very start, $ at the very end  anchors (none by default)
//	%0 .. %9                                any text, bound to that %N
//	%d                                      digits, bound to the next free %N
//	%w                                      a word (letters, digits, _), next free %N
//	%%  %^  %$  %/                          a literal %, ^, $ or /
//	$name                                   a variable, matched literally
//	                                        (name starts with a letter or _)
//	anything else                           literal text
//
// A %N wildcard is lazy unless it ends the pattern, where it is greedy: in
// "%1 hits %2" the first stops at the first " hits ", the last takes the rest
// of the line. %d and %w take the next number after the highest one used to
// their left that no explicit %N in the pattern takes ("%1 gives you %d coins"
// binds the coins to %2, "%w says %1" binds the word to %2).
func Compile(src string) (Compiled, error) {
	runes := []rune(src)
	if len(runes) == 0 {
		return Compiled{}, fmt.Errorf("empty pattern")
	}
	start, end := 0, len(runes)
	anchorStart := runes[0] == '^'
	if anchorStart {
		start = 1
	}
	// A final $ anchors unless a % escapes it: count the %s right before it
	// (%%$ is a literal % and then the anchor, %$ a literal $).
	anchorEnd := false
	if end > start && runes[end-1] == '$' {
		percents := 0
		for k := end - 2; k >= start && runes[k] == '%'; k-- {
			percents++
		}
		anchorEnd = percents%2 == 0
	}
	if anchorEnd {
		end--
	}

	var out, lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			// A literal $ is written \x24, never \$: the VM expands every
			// $name it finds in the template, escaped or not.
			out.WriteString(strings.ReplaceAll(regexp.QuoteMeta(lit.String()), `\$`, `\x24`))
			lit.Reset()
		}
	}
	if anchorStart {
		out.WriteByte('^')
	}

	explicit := map[int]bool{}
	for i := start; i+1 < end; i++ {
		if runes[i] == '%' {
			if n := runes[i+1]; n >= '0' && n <= '9' {
				explicit[int(n-'0')] = true
			}
			i++ // %% and %N are two runes; never read their second as a start
		}
	}

	var groups []int
	used := map[int]bool{}
	highest := 0
	bind := func(n int) error {
		if n > 9 {
			return fmt.Errorf("too many captures: %%d/%%w would be %%%d, the last one is %%9", n)
		}
		if used[n] {
			return fmt.Errorf("%%%d is used twice", n)
		}
		used[n] = true
		if n > highest {
			highest = n
		}
		groups = append(groups, n)
		return nil
	}

	for i := start; i < end; {
		r := runes[i]
		if r == '%' && i+1 < end {
			next := runes[i+1]
			switch {
			case next == '%' || next == '^' || next == '$' || next == '/':
				// %% %^ %$ %/ are the literal character: a % that is
				// not a capture, a ^ at the start or $ at the end that is
				// not an anchor, $name that is not a variable, a leading /
				// that does not make the pattern read as /re/.
				lit.WriteRune(next)
				i += 2
				continue
			case next >= '0' && next <= '9':
				if i+2 < end && runes[i+2] >= '0' && runes[i+2] <= '9' {
					return Compiled{}, fmt.Errorf("%%%c%c: captures go from %%0 to %%9", next, runes[i+2])
				}
				if err := bind(int(next - '0')); err != nil {
					return Compiled{}, err
				}
				flush()
				if i+2 == end {
					out.WriteString(greedyAny)
				} else {
					out.WriteString(lazyAny)
				}
				i += 2
				continue
			case next == 'd' || next == 'w':
				n := highest + 1
				for explicit[n] {
					n++
				}
				if err := bind(n); err != nil {
					return Compiled{}, err
				}
				flush()
				if next == 'd' {
					out.WriteString(digits)
				} else {
					out.WriteString(word)
				}
				i += 2
				continue
			}
		}
		if r == '$' && i+1 < end && isNameStart(runes[i+1]) {
			flush()
			j := i + 1
			for j < end && isNameRune(runes[j]) {
				j++
			}
			out.WriteString(string(runes[i:j]))
			i = j
			continue
		}
		lit.WriteRune(r)
		i++
	}
	flush()
	if anchorEnd {
		out.WriteByte('$')
	}

	c := Compiled{Regex: out.String(), Groups: groups}
	identity := true
	for i, n := range groups {
		if n != i+1 {
			identity = false
			break
		}
	}
	if identity {
		c.Groups = nil
	}
	return c, nil
}

// Template returns the regexp template a rule matches with: the pattern itself
// for regex rules, the translation for simple ones.
func Template(pattern, syntax string) (Compiled, error) {
	if syntax == Pattern {
		return Compile(pattern)
	}
	return Compiled{Regex: pattern}, nil
}

func isNameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// isNameStart is the first rune of a $variable in a simple pattern: a letter
// or _, so a price like $5 stays literal text.
func isNameStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_'
}

// regexFlags are the /re/flags letters that map onto Go regexp inline flags.
const regexFlags = "imsU"

// ParseSlashRegex reads the console and script form of a regexp, /body/flags,
// as JMC writes it. The flags (any of i, m, s, U) become a Go inline flag
// group. ok is false for anything else, which is then a simple pattern.
func ParseSlashRegex(s string) (string, bool) {
	if len(s) < 3 || s[0] != '/' {
		return "", false
	}
	last := strings.LastIndexByte(s, '/')
	if last <= 1 {
		return "", false
	}
	body, flags := s[1:last], s[last+1:]
	for _, f := range flags {
		if !strings.ContainsRune(regexFlags, f) {
			return "", false
		}
	}
	if flags != "" {
		body = "(?" + flags + ")" + body
	}
	return body, true
}

// ParseConsole splits a pattern argument as typed into a console command or a
// script: /re/ is a regexp, anything else a simple pattern.
func ParseConsole(arg string) (pattern, syntax string) {
	if re, ok := ParseSlashRegex(arg); ok {
		return re, Regex
	}
	// %/re/ is the simple pattern /re/: the % only keeps it from reading as a
	// regexp (FormatConsole writes it), so the rule is stored as /re/.
	if strings.HasPrefix(arg, "%/") {
		if _, ok := ParseSlashRegex(arg[1:]); ok {
			return arg[1:], Pattern
		}
	}
	return arg, Pattern
}

// FormatConsole is the inverse of ParseConsole: the text a console command
// or a script writes for a stored pattern, which ParseConsole reads back as
// the same rule. A simple pattern that would read as /re/ is written %/re/.
func FormatConsole(pattern, syntax string) string {
	if syntax == Pattern {
		if _, looksRegex := ParseSlashRegex(pattern); looksRegex {
			return "%" + pattern
		}
		return pattern
	}
	return "/" + pattern + "/"
}

package luascript

import (
	"regexp"
	"strings"
)

var trailingCapture = regexp.MustCompile(`%\d$`)

// tortillaPattern turns a Tortilla/RubyMUD %N pattern into a regexp: %0..%9
// capture any text, everything else is literal, ^ and $ anchor. A pattern
// written /like this/ is a Go (RE2) regexp as is.
func tortillaPattern(p string) (*regexp.Regexp, error) {
	if len(p) >= 2 && strings.HasPrefix(p, "/") && strings.HasSuffix(p, "/") {
		return regexp.Compile(p[1 : len(p)-1])
	}
	var b strings.Builder
	rest := p
	if strings.HasPrefix(rest, "^") {
		b.WriteString("^")
		rest = rest[1:]
	}
	anchorEnd := strings.HasSuffix(rest, "$")
	if anchorEnd {
		rest = rest[:len(rest)-1]
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] == '%' && i+1 < len(rest) && rest[i+1] >= '0' && rest[i+1] <= '9' {
			b.WriteString("(.*?)")
			i++
			continue
		}
		j := i
		for j < len(rest) && !(rest[j] == '%' && j+1 < len(rest) && rest[j+1] >= '0' && rest[j+1] <= '9') {
			j++
		}
		b.WriteString(regexp.QuoteMeta(rest[i:j]))
		i = j - 1
	}
	if anchorEnd {
		b.WriteString("$")
	} else if trailingCapture.MatchString(p) {
		// a trailing capture takes the rest of the line
		s := b.String()
		b.Reset()
		b.WriteString(strings.TrimSuffix(s, "(.*?)") + "(.*)")
	}
	return regexp.Compile(b.String())
}

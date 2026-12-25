package mapper

import (
	"strconv"
	"strings"
)

// sgrState is the colour state a run of ANSI SGR sequences leaves behind,
// normalised so that equal-looking states compare equal: attributes are a set
// ("33;1" is "1;33"), the off codes cancel them ("\x1b[1m\x1b[22m\x1b[33m" is
// "33"), and the 0 inside an extended colour ("38;5;0") is a colour, not a
// reset. See BlockSpec.ContentSGR.
type sgrState struct {
	attrs  uint16 // bit n set: attribute n (1..9) is on
	fg, bg string // "" = default; "33", "38;5;208", "38;2;1;2;3"
}

func (s *sgrState) apply(params string) {
	fields := strings.Split(params, ";")
	for i := 0; i < len(fields); i++ {
		n, err := strconv.Atoi(fields[i])
		if fields[i] == "" {
			n, err = 0, nil
		}
		if err != nil {
			continue
		}
		switch {
		case n == 0:
			*s = sgrState{}
		case n >= 1 && n <= 9:
			s.attrs |= 1 << n
		case n == 22:
			s.attrs &^= 1<<1 | 1<<2
		case n == 23 || n == 24 || n == 27 || n == 28 || n == 29:
			s.attrs &^= 1 << (n - 20)
		case n == 25:
			s.attrs &^= 1<<5 | 1<<6
		case (n >= 30 && n <= 37) || (n >= 90 && n <= 97):
			s.fg = strconv.Itoa(n)
		case n == 39:
			s.fg = ""
		case (n >= 40 && n <= 47) || (n >= 100 && n <= 107):
			s.bg = strconv.Itoa(n)
		case n == 49:
			s.bg = ""
		case n == 38 || n == 48:
			colour, used := extendedColour(n, fields[i+1:])
			if used == 0 {
				return // malformed: the rest of the sequence is meaningless
			}
			if n == 38 {
				s.fg = colour
			} else {
				s.bg = colour
			}
			i += used
		}
	}
}

// extendedColour reads "5;N" or "2;R;G;B" after a 38/48 and returns the
// normalised colour and how many fields it used (0 = malformed).
func extendedColour(base int, rest []string) (string, int) {
	if len(rest) == 0 {
		return "", 0
	}
	want := 0
	switch rest[0] {
	case "5":
		want = 1
	case "2":
		want = 3
	default:
		return "", 0
	}
	if len(rest) < 1+want {
		return "", 0
	}
	parts := []string{strconv.Itoa(base), rest[0]}
	for _, f := range rest[1 : 1+want] {
		v, err := strconv.Atoi(f)
		if err != nil {
			return "", 0
		}
		parts = append(parts, strconv.Itoa(v))
	}
	return strings.Join(parts, ";"), 1 + want
}

// key is the normalised state: attributes ascending, then foreground, then
// background, joined with ';'. "" is the default colour.
func (s sgrState) key() string {
	var parts []string
	for n := 1; n <= 9; n++ {
		if s.attrs&(1<<n) != 0 {
			parts = append(parts, strconv.Itoa(n))
		}
	}
	if s.fg != "" {
		parts = append(parts, s.fg)
	}
	if s.bg != "" {
		parts = append(parts, s.bg)
	}
	return strings.Join(parts, ";")
}

// normalizeSGR is the key of a configured parameter list ("33;1" -> "1;33").
func normalizeSGR(params string) string {
	var s sgrState
	s.apply(params)
	return s.key()
}

// nextCSI splits a CSI sequence off the front of raw: its parameters, its
// final byte and the text after it. ok=false when raw does not start with a
// complete CSI sequence.
func nextCSI(raw string) (params string, final byte, rest string, ok bool) {
	if !strings.HasPrefix(raw, "\x1b[") {
		return "", 0, raw, false
	}
	for i := 2; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c >= 0x30 && c <= 0x3f, c >= 0x20 && c <= 0x2f:
			continue
		case c >= 0x40 && c <= 0x7e:
			return raw[2:i], c, raw[i+1:], true
		default:
			return "", 0, raw, false
		}
	}
	return "", 0, raw, false
}

// readLeadingSGR applies the CSI sequences that open raw: SGR changes the
// state, any other CSI (an erase such as "\x1b[K") is skipped. opened reports
// at least one SGR sequence.
func readLeadingSGR(raw string) (state sgrState, rest string, opened bool) {
	for {
		params, final, after, ok := nextCSI(raw)
		if !ok {
			return state, raw, opened
		}
		if final == 'm' {
			if params != "" && !validSGRParams(params) {
				return state, raw, opened
			}
			state.apply(params)
			opened = true
		}
		raw = after
	}
}

// visibleEndState is the key of the colour the last visible (non-space)
// character of rest is drawn in, starting from state; state's own key when
// rest has no visible text.
func visibleEndState(state sgrState, rest string) string {
	last := state.key()
	for len(rest) > 0 {
		if rest[0] == '\x1b' {
			params, final, after, ok := nextCSI(rest)
			if !ok {
				rest = rest[1:]
				continue
			}
			if final == 'm' && (params == "" || validSGRParams(params)) {
				state.apply(params)
			}
			rest = after
			continue
		}
		if c := rest[0]; c != ' ' && c != '\t' && c != '\r' {
			last = state.key()
		}
		rest = rest[1:]
	}
	return last
}

// Package leakcheck finds real game text (room names and descriptions, zone
// names, character names, chat) in the committed text files of the repository.
//
// It is the repository-wide sibling of the walk-fixture leak check
// (go/cmd/e2e-fixture-leakcheck): that one holds the anonymized walk fixtures
// to "no three-word sequence of the logs at all"; ordinary Russian prose in
// docs, UI strings and test names cannot meet that bar, so this check reports
// what identifies the real game instead:
//
//   - a phrase: a run of at least MinRunWords consecutive words in which every
//     three-word sequence also occurs in the real text (logs, map rooms,
//     commands). Isolated three-word matches ("на севере вы", "вы не можете")
//     are generic Russian and protocol, not a leak;
//   - a real room or zone name of two or more words standing alone as a phrase
//     (quoted, a whole line, between punctuation), e.g. a fixture room hint;
//     a one-word zone name likewise, unless the committed text
//     also writes it in lower case (then it is a dictionary word);
//   - a proper noun: a word the logs write capitalized in the middle
//     of a sentence (characters, creatures, places; at most one lower-case use
//     per ProperRatio), seen there at least MinProperSeen times, and that the committed text never writes in lower
//     case either (if it does, it is a dictionary word: "удалить", "новом").
//
// Everything is compared folded (lower case, ё as е), like the walk-fixture
// check. Files and phrases the rmud room-format profile legitimately needs are
// left out by an explicit allowlist (allowlist.txt).
package leakcheck

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"rubymud/go/internal/e2e/walkfixture"
)

// Thresholds (see the package comment and docs/agents/testing.md).
const (
	// MinRunWords is the shortest run of consecutive words, every
	// three-word window of which is real, that counts as a leaked phrase.
	// Allowlisted words inside the run do not count.
	MinRunWords = 5
	// MinProperSeen is how often the logs must write a word capitalized in
	// mid-sentence (and never lower case) for it to count as a proper noun.
	MinProperSeen = 3
	// ProperRatio: a proper noun is written capitalized mid-sentence at least
	// this many times per lower-case use (players also chat a place name in
	// lower case now and then; a dictionary word like "тупик" is lower case
	// most of the time).
	ProperRatio = 20
	// MinWordLen is the shortest word the proper-noun check looks at.
	MinWordLen = 3
)

// Token is one folded word of a text with where it stands.
type Token struct {
	Word string
	Line int // 1-based
	// Cap: the word starts with an upper-case letter in the original text.
	Cap bool
	// Initial: the word starts a sentence (first on its line, or after .!?…
	// or an opening quote/bracket/dash).
	Initial bool
	// Sep: the text between the previous token and this one holds something
	// other than spaces and letters/digits of a word (a quote, a comma, a
	// line break): this token starts a new phrase.
	Sep bool
	// Wrap: the boundary before this token is only a line wrap — line
	// breaks, spaces and comment markers (// # * ; > -) — so a name wrapped
	// across two comment lines still reads as one phrase.
	Wrap bool
	Cyr  bool
}

// Tokenize splits a text into folded words (letters and digits, as
// walkfixture.Words does) keeping line numbers, capitalization and phrase
// boundaries.
func Tokenize(text string) []Token {
	var out []Token
	line := 1
	initial, sep := true, true
	newline, wrapOnly := false, true
	i := 0
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			start := i
			cyr := false
			for i < len(text) {
				r2, s2 := utf8.DecodeRuneInString(text[i:])
				if !unicode.IsLetter(r2) && !unicode.IsDigit(r2) {
					break
				}
				if unicode.Is(unicode.Cyrillic, r2) {
					cyr = true
				}
				i += s2
			}
			out = append(out, Token{
				Word:    walkfixture.Fold(text[start:i]),
				Line:    line,
				Cap:     unicode.IsUpper(r),
				Initial: initial,
				Sep:     sep,
				Wrap:    sep && newline && wrapOnly,
				Cyr:     cyr,
			})
			initial, sep = false, false
			newline, wrapOnly = false, true
			continue
		}
		if r == '\n' {
			newline = true
		} else if !unicode.IsSpace(r) && !strings.ContainsRune("/#*;>-", r) {
			wrapOnly = false
		}
		switch {
		case r == '-' && i > 0 && i+size < len(text) && wordRuneBefore(text[:i]) && wordRuneAt(text[i+size:]):
			// A hyphen inside a word ("Северо-восточный") joins its parts
			// into one phrase; they still compare as separate words.
		case r == '\n':
			line++
			initial, sep = true, true
		case r == ' ' || r == '\t' || r == '\r':
		case strings.ContainsRune(".!?…«\"'([{<>—–-*#`", r):
			initial, sep = true, true
		default:
			sep = true
		}
		i += size
	}
	return out
}

func wordRuneBefore(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func wordRuneAt(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func trigram(t []Token, i int) string { return t[i].Word + " " + t[i+1].Word + " " + t[i+2].Word }

// Wanted is what the committed files could leak: their trigrams, their
// Cyrillic words and the files' tokens, built before the real text is read so
// that reading it is a set lookup per word.
type Wanted struct {
	Files    map[string][]Token
	Trigrams map[string]bool
	Words    map[string]bool
}

// NewWanted indexes the given files (path -> text).
func NewWanted(files map[string]string) *Wanted {
	w := &Wanted{Files: map[string][]Token{}, Trigrams: map[string]bool{}, Words: map[string]bool{}}
	for path, text := range files {
		toks := Tokenize(text)
		w.Files[path] = toks
		for i := range toks {
			if toks[i].Cyr {
				w.Words[toks[i].Word] = true
			}
			if i+3 <= len(toks) && cyrTrigram(toks, i) {
				w.Trigrams[trigram(toks, i)] = true
			}
		}
	}
	return w
}

// cyrTrigram: at least two of the three words are Cyrillic (the real game is
// Russian; English code tokens are never game text).
func cyrTrigram(t []Token, i int) bool {
	n := 0
	for k := i; k < i+3; k++ {
		if t[k].Cyr {
			n++
		}
	}
	return n >= 2
}

// WordStat counts how the real text writes a word.
type WordStat struct {
	CapMid int // capitalized, not sentence-initial
	Lower  int
}

// Real accumulates what the real text holds of the wanted sets.
type Real struct {
	w        *Wanted
	Trigrams map[string]string // trigram -> first real line holding it
	Words    map[string]*WordStat
	// Names are real room and zone names (and prompt names) as folded words
	// joined by one space -> kind ("room", "zone", "character").
	Names map[string]string
}

// NewReal starts an empty accumulator for w.
func NewReal(w *Wanted) *Real {
	return &Real{w: w, Trigrams: map[string]string{}, Words: map[string]*WordStat{}, Names: map[string]string{}}
}

// Add feeds one line of real text (a log line, a map room field, a command).
func (r *Real) Add(source, text string) {
	toks := Tokenize(text)
	for i := range toks {
		t := toks[i]
		if t.Cyr && r.w.Words[t.Word] {
			st := r.Words[t.Word]
			if st == nil {
				st = &WordStat{}
				r.Words[t.Word] = st
			}
			if !t.Cap {
				st.Lower++
			} else if !t.Initial {
				st.CapMid++
			}
		}
		if i+3 <= len(toks) {
			g := trigram(toks, i)
			if r.w.Trigrams[g] {
				if _, ok := r.Trigrams[g]; !ok {
					r.Trigrams[g] = source + ": " + Clip(text, 100)
				}
			}
		}
	}
}

// AddName records a real room/zone/character name.
func (r *Real) AddName(kind, name string) {
	n := strings.Join(walkfixture.Words(name), " ")
	if n == "" {
		return
	}
	if _, ok := r.Names[n]; !ok {
		r.Names[n] = kind
	}
}

// Finding is one leak in a committed file.
type Finding struct {
	Path   string
	Line   int
	Kind   string // "phrase", "name", "proper noun"
	Match  string // the committed words that match (folded)
	Source string // where the real text holds it
}

// Allow is the reviewed allowlist: files skipped as a whole and phrases
// (folded word sequences) that are not reported anywhere.
type Allow struct {
	Paths   []string // exact paths or prefixes ending in "/"
	Phrases [][]string
	Words   map[string]bool
}

// SkipPath reports whether a file is left out entirely.
func (a *Allow) SkipPath(path string) bool {
	for _, p := range a.Paths {
		if path == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(path, p)) {
			return true
		}
	}
	return false
}

// ParseAllow reads the allowlist format: one entry per line, "path: <path>",
// "phrase: <text>" or "word: <word>"; '#' starts a comment.
func ParseAllow(text string) *Allow {
	a := &Allow{Words: map[string]bool{}}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kind, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(kind) {
		case "path":
			a.Paths = append(a.Paths, val)
		case "phrase":
			if w := walkfixture.Words(val); len(w) > 0 {
				a.Phrases = append(a.Phrases, w)
			}
		case "word":
			a.Words[walkfixture.Fold(val)] = true
		}
	}
	return a
}

// allowedMask marks the tokens covered by an allowed phrase.
func (a *Allow) allowedMask(toks []Token) []bool {
	mask := make([]bool, len(toks))
	for _, ph := range a.Phrases {
		for i := 0; i+len(ph) <= len(toks); i++ {
			match := true
			for k, w := range ph {
				if toks[i+k].Word != w {
					match = false
					break
				}
			}
			if match {
				for k := range ph {
					mask[i+k] = true
				}
			}
		}
	}
	return mask
}

// Findings reports every leak of the wanted files against the real text.
func (r *Real) Findings(allow *Allow) []Finding {
	var out []Finding
	maxNameWords := 0
	for n := range r.Names {
		if k := len(strings.Fields(n)); k > maxNameWords {
			maxNameWords = k
		}
	}
	// A word the committed text itself writes in lower case somewhere is a
	// dictionary word ("удалить", "новом"), not a name, however the logs
	// write it.
	lowerInRepo := map[string]bool{}
	for _, toks := range r.w.Files {
		for _, t := range toks {
			if t.Cyr && !t.Cap {
				lowerInRepo[t.Word] = true
			}
		}
	}
	for path, toks := range r.w.Files {
		mask := allow.allowedMask(toks)
		out = append(out, r.phrases(path, toks, mask)...)
		out = append(out, r.names(path, toks, mask, maxNameWords, lowerInRepo)...)
		for i, t := range toks {
			if !t.Cyr || mask[i] || allow.Words[t.Word] || lowerInRepo[t.Word] || utf8.RuneCountInString(t.Word) < MinWordLen {
				continue
			}
			if st := r.Words[t.Word]; st != nil && st.CapMid >= MinProperSeen && st.Lower*ProperRatio <= st.CapMid {
				out = append(out, Finding{Path: path, Line: t.Line, Kind: "proper noun", Match: t.Word,
					Source: "logs write it capitalized mid-sentence " + itoa(st.CapMid) + "x, lower case " + itoa(st.Lower) + "x"})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}

// phrases finds maximal runs of words whose every trigram is real.
func (r *Real) phrases(path string, toks []Token, mask []bool) []Finding {
	var out []Finding
	hit := func(i int) bool {
		if i+3 > len(toks) || !cyrTrigram(toks, i) {
			return false
		}
		if mask[i] && mask[i+1] && mask[i+2] {
			return false
		}
		_, ok := r.Trigrams[trigram(toks, i)]
		return ok
	}
	for i := 0; i+3 <= len(toks); {
		if !hit(i) {
			i++
			continue
		}
		j := i
		for j+1+3 <= len(toks) && hit(j+1) {
			j++
		}
		words := j - i + 3
		// Allowlisted words (a protocol line the real text continues) do
		// not count towards the run.
		free := 0
		for k := i; k < i+words; k++ {
			if !mask[k] {
				free++
			}
		}
		if free >= MinRunWords {
			ws := make([]string, 0, words)
			for k := i; k < i+words; k++ {
				ws = append(ws, toks[k].Word)
			}
			out = append(out, Finding{Path: path, Line: toks[i].Line, Kind: "phrase", Match: strings.Join(ws, " "), Source: r.Trigrams[trigram(toks, i)]})
		}
		i = j + 1
	}
	return out
}

// boundaryBefore reports whether a phrase starts at token i: after
// punctuation or a line edge, or where the script changes (a Russian name
// inside an English comment stands alone: "from Жмыхорские ворота").
func boundaryBefore(toks []Token, i int) bool {
	return i == 0 || i >= len(toks) || toks[i].Sep || toks[i].Cyr != toks[i-1].Cyr
}

// names finds real names standing alone as a phrase: preceded and followed
// by a phrase boundary (see boundaryBefore). A name may wrap across comment
// lines (Token.Wrap). A name of two or more
// words counts as it is; a one-word name only when it is a zone, written
// capitalized there and never in lower case anywhere in the
// committed text (one-word room names are dictionary words: "Тупик").
func (r *Real) names(path string, toks []Token, mask []bool, maxWords int, lowerInRepo map[string]bool) []Finding {
	var out []Finding
	for i := range toks {
		if !boundaryBefore(toks, i) {
			continue
		}
		if t := toks[i]; t.Cyr && t.Cap && !mask[i] && !lowerInRepo[t.Word] && boundaryBefore(toks, i+1) {
			if kind := r.Names[t.Word]; kind == "zone" {
				out = append(out, Finding{Path: path, Line: t.Line, Kind: "name", Match: t.Word, Source: "real " + kind + " name"})
			}
		}
		var b strings.Builder
		for k := 0; k < maxWords && i+k < len(toks); k++ {
			if k > 0 {
				if (toks[i+k].Sep && !toks[i+k].Wrap) || toks[i+k].Cyr != toks[i+k-1].Cyr {
					break
				}
				b.WriteByte(' ')
			}
			b.WriteString(toks[i+k].Word)
			if k == 0 {
				continue
			}
			end := i + k + 1
			if !boundaryBefore(toks, end) {
				continue
			}
			allowed := true
			for m := i; m < end; m++ {
				if !mask[m] {
					allowed = false
				}
			}
			if allowed {
				continue
			}
			if kind, ok := r.Names[b.String()]; ok {
				out = append(out, Finding{Path: path, Line: toks[i].Line, Kind: "name", Match: b.String(), Source: "real " + kind + " name"})
			}
		}
	}
	return out
}

// Clip shortens s to n runes.
func Clip(s string, n int) string {
	rs := []rune(s)
	if len(rs) > n {
		return string(rs[:n]) + "…"
	}
	return s
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

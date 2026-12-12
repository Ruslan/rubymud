package walkfixture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// OrdinaryWords are the plain Russian words the invented text is glued with
// (word lists in words.go and the server's fixed lines). The leak check
// allows them in real text; every other word of a fixture must be absent from
// the recorded logs altogether.
func OrdinaryWords() map[string]bool {
	out := map[string]bool{}
	add := func(list ...string) {
		for _, s := range list {
			for _, w := range Words(s) {
				out[w] = true
			}
		}
	}
	add(hintAdjectives...)
	add(hintNouns...)
	add(verbs...)
	add(preps...)
	add(adverbs...)
	add(noiseVerbs...)
	add("у", "здесь", "и", "повсюду", "падь", "пустошь", "низина", "гряда", "окраина")
	protocol, invented := ServerTexts()
	add(protocol...)
	for _, line := range invented {
		for _, w := range Words(line) {
			if !looksInvented(w) {
				out[w] = true
			}
		}
	}
	return out
}

// looksInvented reports whether a word is built from the pseudo-word
// syllables (heads + mids + tails) rather than taken from a dictionary.
func looksInvented(w string) bool {
	for _, h := range syllableHeads {
		if strings.HasPrefix(w, h) && len([]rune(w)) > len([]rune(h))+2 {
			return true
		}
	}
	return false
}

// Words splits text into lowercase words (letters and digits).
func Words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// Trigrams returns every run of three consecutive words of s.
func Trigrams(s string) []string {
	w := Words(s)
	var out []string
	for i := 0; i+3 <= len(w); i++ {
		out = append(out, w[i]+" "+w[i+1]+" "+w[i+2])
	}
	return out
}

// FixtureText is one piece of committed text with where it comes from.
type FixtureText struct {
	Where string
	Text  string
	// Protocol marks a line the rmud profile itself defines (refusals,
	// darkness): real game text by necessity, already part of the profile.
	Protocol bool
	// Command marks a scripted command (checked against AllowedCommand).
	Command bool
}

// CommittedTexts collects every string the committed walk fixtures and the
// replay server can show: fixture rooms, zones, titles, commands, and the
// server's fixed lines.
func CommittedTexts(fixtureDirs ...string) ([]FixtureText, error) {
	var out []FixtureText
	for _, dir := range fixtureDirs {
		paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			return nil, err
		}
		sort.Strings(paths)
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			var f Fixture
			if err := json.Unmarshal(data, &f); err != nil {
				return nil, err
			}
			name := filepath.Base(path)
			out = append(out,
				FixtureText{Where: name + " zone", Text: f.Zone},
				FixtureText{Where: name + " title", Text: f.Title},
				FixtureText{Where: name + " about", Text: f.About},
			)
			for _, r := range f.Rooms {
				where := name + " room " + itoa(r.ID)
				out = append(out, FixtureText{Where: where + " hint", Text: r.Hint}, FixtureText{Where: where + " desc", Text: strings.Join(r.Desc, " ")})
				for _, n := range r.Noise {
					out = append(out, FixtureText{Where: where + " noise", Text: n})
				}
			}
			for i, s := range f.Steps {
				if s.Cmd != "" {
					out = append(out, FixtureText{Where: name + " step " + itoa(i) + " cmd", Text: s.Cmd, Command: true})
				}
			}
			// Any other string anywhere in the file (future fields) is checked too.
			var generic any
			_ = json.Unmarshal(data, &generic)
			walkStrings(generic, func(s string) {
				out = append(out, FixtureText{Where: name + " (any string)", Text: s})
			})
		}
	}
	protocol, invented := ServerTexts()
	for _, line := range protocol {
		out = append(out, FixtureText{Where: "server protocol line", Text: line, Protocol: true})
	}
	for _, line := range invented {
		out = append(out, FixtureText{Where: "server line", Text: line})
	}
	return out, nil
}

// structuralKeys hold geometry and protocol vocabulary (exits letters,
// directions, step kinds, refusal/message kinds); commands are checked
// against AllowedCommand instead.
var structuralKeys = map[string]bool{"exits": true, "dir": true, "kind": true, "refuse": true, "say": true, "cmd": true, "mode": true, "reason": true, "confidence": true}

func walkStrings(v any, visit func(string)) {
	switch x := v.(type) {
	case string:
		visit(x)
	case []any:
		for _, e := range x {
			walkStrings(e, visit)
		}
	case map[string]any:
		for k, e := range x {
			if !structuralKeys[k] {
				walkStrings(e, visit)
			}
		}
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TimeLike matches clock times and dates, which a fixture must not carry.
var TimeLike = regexp.MustCompile(`\b\d{1,2}:\d{2}(:\d{2})?\b|\b\d{4}-\d{2}-\d{2}\b`)

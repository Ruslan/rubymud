package walkfixture

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"rubymud/go/internal/mapimport"
)

// glueWords are the genuine dictionary words the invented server lines are
// written with (prepositions, pronouns, a few verbs). They are listed one by
// one on purpose: a word added to a server line is NOT allowed in real text
// unless it is added here too, so a real name slipped into a message is still
// caught. TestInventedServerLinesUseOnlyGlueAndInventedWords keeps this honest.
var glueWords = []string{
	"с", "у", "и", "за", "вас", "вы", "прочь", "вокруг", "вместе", "куда", "то",
	"чья", "воля", "словно", "всё", "наугад", "сквозь", "иначе", "стало", "воздух",
	"хлопнул", "дрогнула", "своды", "сомкнулись", "накрыл", "отступил",
	"выдернула", "шагаете", "следом", "унесло", "присели", "перевести", "дух",
	"поднялись", "отряхнув", "створка", "натугой", "подалась", "скрипнув",
	"закрыта", "бросив", "рванули", "не", "понял", "ваших", "слов", "плот", "из",
	"нужен", "проводником", "хмарь", "хмарью",
	// zone tails (zoneText)
	"падь", "пустошь", "низина", "гряда", "окраина",
	// room prose glue (descText)
	"здесь", "повсюду",
}

// OrdinaryWords are the dictionary words invented text is glued with: the
// word lists of words.go and glueWords. The leak check allows them in real
// text; every other word of a fixture or server line must be absent from the
// recorded logs altogether.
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
	add(glueWords...)
	return out
}

// looksInvented reports whether a word is built from the pseudo-word
// syllables (heads + mids + tails) rather than taken from a dictionary.
func looksInvented(w string) bool {
	for _, h := range syllableHeads {
		h = Fold(h)
		if strings.HasPrefix(w, h) && len([]rune(w)) > len([]rune(h))+2 {
			return true
		}
	}
	return false
}

// Fold is the comparison form of all leak-check text: lower case, ё as е.
func Fold(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "ё", "е")
}

// FoldName is the comparison form of a room or zone name.
func FoldName(s string) string { return Fold(mapimport.NormText(s)) }

// Words splits text into folded words (letters and digits).
func Words(s string) []string {
	return strings.FieldsFunc(Fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// Trigrams returns every run of three consecutive (folded) words of s.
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
	// darkness, scan prefixes): real game text by necessity, already part of
	// the profile.
	Protocol bool
	// Command marks a scripted command (checked against AllowedCommand).
	Command bool
}

// CommittedTexts collects every string the committed walk fixtures and the
// replay server can show: fixture rooms, zones, titles, commands, the server's
// fixed lines, every prompt it can print and every scan line it can answer.
// Fixtures are loaded through LoadFixture, so structural fields (exits,
// directions, kinds, message kinds, expectation enums) are held to their
// closed vocabularies before their text is left out.
func CommittedTexts(fixtureDirs ...string) ([]FixtureText, error) {
	var out []FixtureText
	exitsSeen := map[string]bool{}
	for _, dir := range fixtureDirs {
		paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			return nil, err
		}
		sort.Strings(paths)
		for _, path := range paths {
			f, err := LoadFixture(path)
			if err != nil {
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
				for _, p := range ScanPrefixes() {
					out = append(out, FixtureText{Where: where + " scan line", Text: ScanLine(p, r.Hint)})
				}
				exitsSeen[r.Exits] = true
			}
			for i, s := range f.Steps {
				if s.Cmd != "" {
					out = append(out, FixtureText{Where: name + " step " + itoa(i) + " cmd", Text: s.Cmd, Command: true})
				}
				if s.Exits != "" {
					exitsSeen[s.Exits] = true
				}
			}
			// Every other string anywhere in the file (future fields) is checked
			// too. A structural field is left out only when its value is valid
			// for that field; anything else is scanned as text.
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			var generic any
			if err := json.Unmarshal(data, &generic); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			walkStrings(generic, "", func(key, s string) {
				if valid, structural := StructuralValueOK(key, s); structural && valid {
					return
				}
				out = append(out, FixtureText{Where: name + " field " + key, Text: s})
			})
		}
	}
	protocol, invented := ServerTexts()
	for _, line := range append(protocol, ScanPrefixes()...) {
		out = append(out, FixtureText{Where: "server protocol line", Text: line, Protocol: true})
	}
	for _, line := range invented {
		out = append(out, FixtureText{Where: "server line", Text: line})
	}
	exits := make([]string, 0, len(exitsSeen))
	for e := range exitsSeen {
		exits = append(exits, e)
	}
	sort.Strings(exits)
	for _, e := range exits {
		for tick := 0; tick < PromptCycle; tick++ {
			out = append(out, FixtureText{Where: "server prompt", Text: RenderPrompt(e, tick)})
		}
	}
	return out, nil
}

func walkStrings(v any, key string, visit func(key, s string)) {
	switch x := v.(type) {
	case string:
		visit(key, x)
	case []any:
		for _, e := range x {
			walkStrings(e, key, visit)
		}
	case map[string]any:
		for k, e := range x {
			walkStrings(e, k, visit)
		}
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TimeLike matches clock times and dates, which a fixture must not carry.
var TimeLike = regexp.MustCompile(`\b\d{1,2}:\d{2}(:\d{2})?\b|\b\d{4}-\d{2}-\d{2}\b`)

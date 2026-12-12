package walkfixture

import (
	"fmt"
	"strings"
)

// Invented vocabulary. Room text in a fixture is built only from these lists:
// pseudo-words assembled from syllables, glued with a few ordinary Russian
// words so the text still looks like rmud prose to the room parser. Every
// template keeps at most two ordinary words in a row and puts a pseudo-word
// between them, so no three-word sequence of a fixture can come from real game
// text (the leak check, make e2e-fixture-leakcheck, verifies that against the
// recorded logs).

var syllableHeads = []string{"жмы", "шу", "зя", "кве", "тсо", "фы", "глю", "мни", "дре", "пью", "щу", "хля", "брю", "цви", "ёжи", "вру", "сны", "трё", "кри", "ву", "ожу", "плю", "мзо", "гхэ"}
var syllableMids = []string{"хо", "вр", "бр", "ли", "ну", "дя", "мо", "зе", "ры", "щё", "пя", "ти", "гу", "фе", "ля", "чо"}
var nounTails = []string{"ра", "рик", "рина", "лень", "мша", "нок", "вица", "ржа", "тень", "плок", "дырь", "ница"}
var adjTails = []string{"ский", "ной", "чатый", "листый", "овый", "жный"}

// pseudo returns the n-th pseudo-word of a family (deterministic, distinct
// for distinct n within a family).
func pseudo(n int, tails []string) string {
	h := syllableHeads[n%len(syllableHeads)]
	n /= len(syllableHeads)
	m := syllableMids[n%len(syllableMids)]
	n /= len(syllableMids)
	t := tails[n%len(tails)]
	n /= len(tails)
	word := h + m + t
	if n > 0 {
		word = h + m + syllableMids[(n-1)%len(syllableMids)] + t
	}
	return word
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// Ordinary words used between pseudo-words (adjectives agree loosely; the
// parser does not care, a reader sees Russian-looking prose).
var hintAdjectives = []string{"Старая", "Сырая", "Тихая", "Узкая", "Кривая", "Дальняя", "Нижняя", "Пустая", "Светлая", "Глухая"}
var hintNouns = []string{"тропа", "галерея", "просека", "пещера", "площадка", "лестница", "застава", "отмель", "чаща", "палата"}

// hintText is the n-th invented room name.
func hintText(n int) string {
	p := pseudo(n*7+3, nounTails)
	switch n % 4 {
	case 0:
		return hintAdjectives[(n/4)%len(hintAdjectives)] + " " + p
	case 1:
		return capitalize(p) + " у " + pseudo(n*5+1, nounTails)
	case 2:
		return capitalize(pseudo(n*3+2, adjTails)) + " " + hintNouns[(n/4)%len(hintNouns)]
	default:
		return capitalize(p)
	}
}

var verbs = []string{"тянется", "стелется", "шуршит", "темнеет", "мерцает", "пахнет", "гудит", "дремлет", "клонится", "блестит", "крошится", "журчит"}
var preps = []string{"вдоль", "под", "над", "среди", "возле", "сквозь", "за", "между"}
var adverbs = []string{"едва", "густо", "лениво", "глухо", "робко", "вязко", "ровно"}

// sentence is the n-th invented description sentence. Each template keeps
// ordinary words in runs of at most two, separated by pseudo-words.
func sentence(n int) string {
	a := pseudo(n*11+5, nounTails)
	b := pseudo(n*13+7, nounTails)
	c := pseudo(n*17+9, adjTails)
	v := verbs[n%len(verbs)]
	p := preps[(n/3)%len(preps)]
	adv := adverbs[(n/5)%len(adverbs)]
	switch n % 6 {
	case 0:
		return fmt.Sprintf("%s %s %s %s.", capitalize(c), a, v, b)
	case 1:
		return fmt.Sprintf("Здесь %s %s %s %s %s.", a, adv, v, b, c)
	case 2:
		return fmt.Sprintf("%s %s %s, %s %s.", capitalize(p), a, v, c, b)
	case 3:
		return fmt.Sprintf("%s %s %s %s %s.", capitalize(adv), v, a, p, b)
	case 4:
		return fmt.Sprintf("%s %s, и %s %s %s.", capitalize(a), v, c, b, adv)
	default:
		return fmt.Sprintf("Повсюду %s %s, %s %s.", c, a, v, b)
	}
}

// descText is the n-th invented description of roughly `runes` characters.
func descText(n, runes int) string {
	if runes < 40 {
		runes = 40
	}
	var parts []string
	total := 0
	for i := 0; total < runes || len(parts) == 0; i++ {
		s := sentence(n*7 + i)
		parts = append(parts, s)
		total += len([]rune(s)) + 1
		if len(parts) >= 9 {
			break
		}
	}
	return strings.Join(parts, " ")
}

// zoneText is the n-th invented zone name.
func zoneText(n int) string {
	kinds := []string{"падь", "пустошь", "низина", "гряда", "окраина"}
	return capitalize(pseudo(n*19+11, adjTails)) + " " + kinds[n%len(kinds)]
}

var noiseVerbs = []string{"дремлет здесь", "бродит поблизости", "лежит здесь", "сидит тут", "валяется здесь"}

// noiseText is the n-th invented creature/object line printed after exits.
func noiseText(n int) string {
	return capitalize(pseudo(n*23+13, adjTails)) + " " + pseudo(n*29+17, nounTails) + " " + noiseVerbs[n%len(noiseVerbs)] + "."
}

// wrapLines wraps prose into rmud-like description lines.
func wrapLines(text string, width int) []string {
	var lines []string
	var cur strings.Builder
	for _, word := range strings.Fields(text) {
		if cur.Len() > 0 && len([]rune(cur.String()))+1+len([]rune(word)) > width {
			lines = append(lines, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(word)
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

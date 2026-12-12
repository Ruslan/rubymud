package walkfixture

import (
	"strings"
	"testing"
)

// Every word of an invented server line is either built from the pseudo-word
// syllables or listed in glueWords one by one; a name added to a message
// without being listed is left to the leak check, which fails if it is real.
func TestInventedServerLinesUseOnlyGlueAndInventedWords(t *testing.T) {
	ordinary := OrdinaryWords()
	_, invented := ServerTexts()
	for _, line := range invented {
		for _, w := range Words(line) {
			if !ordinary[w] && !looksInvented(w) {
				t.Errorf("server line %q: %q is neither invented nor a listed glue word", line, w)
			}
		}
	}
}

// The whitelist is the explicit word lists only: the words of a server line
// are not allowed in real text just because the line uses them.
func TestOrdinaryWordsDoNotCoverServerLinesWholesale(t *testing.T) {
	saved := sayLines["other"]
	sayLines["other"] = []string{"Вас окликнул Тестоименник."}
	defer func() { sayLines["other"] = saved }()
	if OrdinaryWords()["тестоименник"] {
		t.Fatal("a word added to a server line became an ordinary word")
	}
}

func TestValidExits(t *testing.T) {
	for _, ok := range []string{"N", "N E S W U D", "(N) S", "none", "(D)"} {
		if !ValidExits(ok) {
			t.Errorf("ValidExits(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", " N", "N  S", "n", "NE", "(N", "N)", "none N", "N Тест", "север", "(Створка)"} {
		if ValidExits(bad) {
			t.Errorf("ValidExits(%q) = true", bad)
		}
	}
}

func TestStructuralValuesAreClosedVocabularies(t *testing.T) {
	for _, c := range []struct{ key, value string }{
		{"say", "Вас окликнул Тестоименник."}, {"refuse", "Тестоименник"}, {"mode", "Тестоименник"},
		{"reason", "Тестоименник"}, {"confidence", "Тестоименник"}, {"dir", "Тестоименник"},
		{"kind", "Тестоименник"}, {"exits", "N Тестоименник"}, {"cmd", "сказать Тестоименник"},
	} {
		valid, structural := StructuralValueOK(c.key, c.value)
		if !structural || valid {
			t.Errorf("StructuralValueOK(%q, %q) = %v, %v; want a structural field rejecting free text", c.key, c.value, valid, structural)
		}
	}
	if _, structural := StructuralValueOK("hint", "x"); structural {
		t.Error("hint must be scanned as text, not treated as structural")
	}
}

func TestFoldTreatsYoAsYeAndIgnoresCase(t *testing.T) {
	if got := strings.Join(Words("Ёжик ЁЛКА ёлка"), " "); got != "ежик елка елка" {
		t.Fatalf("Words folded = %q", got)
	}
	if FoldName("Тёмная Чаща") != FoldName("темная чаща") {
		t.Fatal("names differing only in ё and case must compare equal")
	}
}

func TestCommittedTextsCoverPromptsAndScanLines(t *testing.T) {
	texts, err := CommittedTexts("../../../../e2e/fixtures/walks")
	if err != nil {
		t.Fatal(err)
	}
	var prompts, scans int
	for _, x := range texts {
		switch {
		case x.Where == "server prompt":
			prompts++
		case strings.HasSuffix(x.Where, " scan line"):
			scans++
		}
	}
	if prompts < PromptCycle || scans == 0 {
		t.Fatalf("prompts=%d scan lines=%d: every printable prompt and scan line must be checked", prompts, scans)
	}
}

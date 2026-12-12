package leakcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// All text below is invented ("тестовая локация"); none of it is game text.

func TestTokenizeKeepsLinesCapitalizationAndPhraseBoundaries(t *testing.T) {
	toks := Tokenize("Hint: \"Жмыхорская падь\"\nвы Видите Брумзеля. Далее")
	want := []struct {
		word    string
		line    int
		cap     bool
		initial bool
		sep     bool
	}{
		{"hint", 1, true, true, true},
		{"жмыхорская", 1, true, true, true},
		{"падь", 1, false, false, false},
		{"вы", 2, false, true, true},
		{"видите", 2, true, false, false},
		{"брумзеля", 2, true, false, false},
		{"далее", 2, true, true, true},
	}
	if len(toks) != len(want) {
		t.Fatalf("got %d tokens: %+v", len(toks), toks)
	}
	for i, w := range want {
		g := toks[i]
		if g.Word != w.word || g.Line != w.line || g.Cap != w.cap || g.Initial != w.initial || g.Sep != w.sep {
			t.Errorf("token %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestFoldsYoAndCase(t *testing.T) {
	if got := Tokenize("Ёлкин")[0].Word; got != "елкин" {
		t.Fatalf("folded %q", got)
	}
}

func scan(t *testing.T, files map[string]string, real []string, names map[string]string, allow string) []Finding {
	t.Helper()
	w := NewWanted(files)
	r := NewReal(w)
	for _, line := range real {
		r.Add("log", line)
	}
	for n, kind := range names {
		r.AddName(kind, n)
	}
	return r.Findings(ParseAllow(allow))
}

func kinds(fs []Finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path+":"+itoa(f.Line)+" "+f.Kind+" "+f.Match)
	}
	return strings.Join(out, "\n")
}

func TestPhraseNeedsFiveConsecutiveRealWords(t *testing.T) {
	real := []string{"Сизая хмарь стелется над кочками жмыхоры у самой воды."}
	files := map[string]string{
		"five.go": `desc := "Хмарь стелется над кочками жмыхоры, дальше ничего."`,
		"four.go": `desc := "Хмарь стелется над кочками, дальше ничего."`,
		// A string split over lines is still one run of words.
		"split.go": `a := "сизая хмарь стелется " +
	"над кочками жмыхоры"`,
	}
	got := scan(t, files, real, nil, "")
	if len(got) != 2 || got[0].Path != "five.go" || got[0].Match != "хмарь стелется над кочками жмыхоры" || got[1].Path != "split.go" || got[1].Line != 1 {
		t.Fatalf("findings:\n%s", kinds(got))
	}
}

func TestAllowedProtocolWordsDoNotCountTowardsARun(t *testing.T) {
	real := []string{"Тропа уходит вбок. Брумзель не пускает вас дальше по тропе."}
	files := map[string]string{"a.go": `"Брумзель не пускает вас дальше по тропе."`}
	if got := scan(t, files, real, nil, ""); len(got) == 0 {
		t.Fatal("unallowed run not reported")
	}
	allow := "phrase: не пускает вас дальше\nword: Брумзель"
	if got := scan(t, files, real, nil, allow); len(got) != 0 {
		t.Fatalf("allowlisted protocol still reported:\n%s", kinds(got))
	}
}

func TestRealNameStandingAloneIsReported(t *testing.T) {
	names := map[string]string{"Жмыхорская падь": "room", "Кочки": "room"}
	files := map[string]string{
		"quoted.ts": `const hint = "Жмыхорская  падь";`,
		"inline.md": "мы шли через жмыхорская падь была рядом",
		"single.go": `hint: "Кочки"`,
	}
	got := scan(t, files, nil, names, "")
	if len(got) != 1 || got[0].Path != "quoted.ts" || got[0].Kind != "name" {
		t.Fatalf("findings:\n%s", kinds(got))
	}
}

func TestHyphenatedRealNameIsOnePhrase(t *testing.T) {
	names := map[string]string{"Северо-жмыхорский угол": "room"}
	files := map[string]string{
		"a.go": `hint: "Северо-жмыхорский угол",`,
		"b.md": "граница - жмыхорский угол",
	}
	got := scan(t, files, nil, names, "")
	if len(got) != 1 || got[0].Path != "a.go" || got[0].Match != "северо жмыхорский угол" {
		t.Fatalf("findings:\n%s", kinds(got))
	}
}

func TestNameWrappedInACommentOrInsideEnglishIsReported(t *testing.T) {
	names := map[string]string{"Жмыхорские ворота": "room"}
	files := map[string]string{
		"wrap.go":    "// the corridor from Жмыхорские\n// ворота: a hub with a pipe",
		"english.ts": "// e.g. both Жмыхорские ворота rooms",
		"prose.md":   "мы вышли за жмыхорские\nворота и пошли",
		"broken.go":  "// Жмыхорские, ворота",
	}
	got := scan(t, files, nil, names, "")
	if len(got) != 2 || got[0].Path != "english.ts" || got[1].Path != "wrap.go" || got[1].Line != 1 {
		t.Fatalf("findings:\n%s", kinds(got))
	}
}

func TestOneWordZoneNameStandingAloneIsReported(t *testing.T) {
	names := map[string]string{"Жмыхорье": "zone", "Кочки": "room"}
	files := map[string]string{
		"zone.ts":  `zone: "Жмыхорье",`,
		"room.go":  `hint: "Кочки"`,
		"prose.md": "Жмыхорье лежит севернее",
	}
	got := scan(t, files, nil, names, "")
	if len(got) != 1 || got[0].Path != "zone.ts" || got[0].Match != "жмыхорье" {
		t.Fatalf("findings:\n%s", kinds(got))
	}
	// A word the committed text also writes in lower case is a dictionary word.
	files["other.md"] = "вокруг сплошное жмыхорье"
	if got := scan(t, files, nil, names, ""); len(got) != 0 {
		t.Fatalf("findings:\n%s", kinds(got))
	}
}

func TestProperNounFromCapitalizationInTheLogs(t *testing.T) {
	var real []string
	for i := 0; i < 3; i++ {
		real = append(real, "Вы видите Брумзеля и кочку.", "Рядом кочка, а за ней Кочка.")
	}
	files := map[string]string{
		"a.go": `leader := "Брумзеля"`,
		"b.go": `hint := "Кочка"`, // lower case in the logs: a dictionary word
	}
	got := scan(t, files, real, nil, "")
	if len(got) != 1 || got[0].Path != "a.go" || got[0].Kind != "proper noun" {
		t.Fatalf("findings:\n%s", kinds(got))
	}
	// The repository itself writing the word in lower case makes it a word.
	files["c.md"] = "брумзеля тут нет"
	if got := scan(t, files, real, nil, ""); len(got) != 0 {
		t.Fatalf("findings:\n%s", kinds(got))
	}
}

func TestAllowSkipPath(t *testing.T) {
	a := ParseAllow("# comment\npath: go/x.json\npath: docs/gen/\n")
	for path, want := range map[string]bool{"go/x.json": true, "go/x.json.bak": false, "docs/gen/a.md": true, "docs/general.md": false} {
		if a.SkipPath(path) != want {
			t.Errorf("SkipPath(%q) != %v", path, want)
		}
	}
}

func TestDefaultAllowlistIsSmall(t *testing.T) {
	a := DefaultAllow()
	if n := len(a.Paths) + len(a.Phrases) + len(a.Words); n == 0 || n > 40 {
		t.Fatalf("allowlist has %d entries; keep it a short reviewed list", n)
	}
}

func TestReportPathAllowedOnlyInRepoTmpOrSystemTemp(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "work", "tmp", "checkout")
	for path, want := range map[string]bool{
		filepath.Join(root, "tmp", "leakcheck-repo", "report.txt"): true,
		filepath.Join(os.TempDir(), "x", "report.txt"):             true,
		filepath.Join(root, "report.txt"):                          false, // under /work/tmp/, not <repo>/tmp/
		filepath.Join(root, "tmp"):                                 false,
		filepath.Join(root, "tmpx", "report.txt"):                  false,
		filepath.Join(root, "docs", "tmp", "report.txt"):           false,
	} {
		if got := ReportPathAllowed(path, root); got != want {
			t.Errorf("ReportPathAllowed(%q) = %v, want %v", path, got, want)
		}
	}
}

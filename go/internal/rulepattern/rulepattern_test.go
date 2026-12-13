package rulepattern

import (
	"reflect"
	"regexp"
	"testing"
)

func TestCompileTranslatesSimplePatterns(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		regex  string
		groups []int
	}{
		{"no anchors by default", "%1 ударил %2", `(.*?) ударил (.*)`, nil},
		{"explicit start anchor", "^%1 ударил %2", `^(.*?) ударил (.*)`, nil},
		{"explicit both anchors", "^%1 ударил %2$", `^(.*?) ударил (.*)$`, nil},
		{"middle lazy, trailing greedy", "%1 and %2 and %3", `(.*?) and (.*?) and (.*)`, nil},
		{"wildcard before literal tail stays lazy", "%1 опыта.", `(.*?) опыта\.`, nil},
		{"regex metacharacters are literal", "Вы получили (%1) [x]+? {a|b}.*$", `Вы получили \((.*?)\) \[x\]\+\? \{a\|b\}\.\*$`, nil},
		{"variables are kept as tokens", "$lider сказал %1", `$lider сказал (.*)`, nil},
		{"cyrillic variable names", "^$вожак шепчет", `^$вожак шепчет`, nil},
		{"literal dollar not followed by a name", "цена 5$ и %1", `цена 5\x24 и (.*)`, nil},
		{"double percent is a literal percent", "%% загрузки: %1", `% загрузки: (.*)`, nil},
		{"lone percent is literal", "50% done", `50% done`, nil},
		{"escaped capture is literal text", "%%1 и %1", `%1 и (.*)`, nil},
		{"word before explicit %1 takes %2, digits after take %3", "%w: %1 (%d)", `([\p{L}\p{N}_]+): (.*?) \(([0-9]+)\)`, []int{2, 1, 3}},
		{"digits", "Вы получили %d монет", `Вы получили ([0-9]+) монет`, nil},
		{"word", "%w сказал %1", `([\p{L}\p{N}_]+) сказал (.*)`, []int{2, 1}},
		{"typed capture takes the next number", "%1 дал %d монет", `(.*?) дал ([0-9]+) монет`, nil},
		{"out of order captures are remapped", "%2 ударил %1", `(.*?) ударил (.*)`, []int{2, 1}},
		{"%0 binds to a capture", "%0 ушел", `(.*?) ушел`, []int{0}},
		{"only anchors", "^$", `^$`, nil},
		{"dollar alone", "$", `$`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Compile(tc.src)
			if err != nil {
				t.Fatalf("Compile(%q): %v", tc.src, err)
			}
			if got.Regex != tc.regex {
				t.Fatalf("Compile(%q).Regex = %q, want %q", tc.src, got.Regex, tc.regex)
			}
			if !reflect.DeepEqual(got.Groups, tc.groups) {
				t.Fatalf("Compile(%q).Groups = %v, want %v", tc.src, got.Groups, tc.groups)
			}
			if _, err := regexp.Compile(got.Regex); err != nil {
				t.Fatalf("generated regex %q does not compile: %v", got.Regex, err)
			}
		})
	}
}

func TestCompileRejectsAmbiguousCaptures(t *testing.T) {
	for _, src := range []string{"", "%1 и %1", "%10 hits", "%1 %2 %3 %4 %5 %6 %7 %8 %9 %d"} {
		if got, err := Compile(src); err == nil {
			t.Errorf("Compile(%q) = %+v, want an error", src, got)
		}
	}
}

// What the generated regex matches: the semantics users rely on.
func TestCompiledPatternsMatchLikeMudClients(t *testing.T) {
	cases := []struct {
		src     string
		line    string
		matches bool
		capture []string
	}{
		// Unanchored: the text may sit anywhere in the line.
		{"ударил", "Тролль сильно ударил вас.", true, nil},
		{"^ударил", "Тролль ударил вас.", false, nil},
		// Lazy middle, greedy tail.
		{"%1 ударил %2", "Тролль ударил вас, и гоблин ударил вас.", true, []string{"Тролль", "вас, и гоблин ударил вас."}},
		// Anchored both ends: nothing may follow.
		{"^%1 waves at you.$", "Ilsa waves at you. Twice.", false, nil},
		// The dot is literal, not "any character".
		{"^%1 waves at you.$", "Ilsa waves at you!", false, nil},
		{"^%w waves at you.$", "Then Ilsa waves at you.", false, nil},
		{"^%w waves at you.$", "Ильза waves at you.", true, []string{"Ильза"}},
		{"Вы получили %d монет", "Вы получили 42 монет.", true, []string{"42"}},
		{"Вы получили %d монет", "Вы получили много монет.", false, nil},
	}
	for _, tc := range cases {
		c, err := Compile(tc.src)
		if err != nil {
			t.Fatalf("Compile(%q): %v", tc.src, err)
		}
		m := regexp.MustCompile(c.Regex).FindStringSubmatch(tc.line)
		if (m != nil) != tc.matches {
			t.Fatalf("%q on %q: matched=%v, want %v (regex %q)", tc.src, tc.line, m != nil, tc.matches, c.Regex)
		}
		if tc.capture != nil && !reflect.DeepEqual(m[1:], tc.capture) {
			t.Fatalf("%q on %q: captures %q, want %q", tc.src, tc.line, m[1:], tc.capture)
		}
	}
}

func TestParseSlashRegex(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"/^foo (.*)$/", "^foo (.*)$", true},
		{"/a/b/", "a/b", true},
		{"/привет/i", "(?i)привет", true},
		{"/x/is", "(?is)x", true},
		{"/x/g", "", false},
		{"/foo/bar", "", false},
		{"//", "", false},
		{"/", "", false},
		{"foo", "", false},
		{"^/x/", "", false},
	}
	for _, tc := range cases {
		got, ok := ParseSlashRegex(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseSlashRegex(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestConsoleFormRoundTrips(t *testing.T) {
	for _, tc := range []struct{ pattern, syntax string }{
		{"^(\\w+) waves$", Regex},
		{"(?i)a/b", Regex},
		{"%1 waves", Pattern},
		{"^$foe blocks", Pattern},
		// Simple patterns that would read back as /re/ are written %/re/.
		{"/help/", Pattern},
		{"/w/i", Pattern},
		{"/a/b/", Pattern},
		{"/x", Pattern},
	} {
		text := FormatConsole(tc.pattern, tc.syntax)
		p, s := ParseConsole(text)
		if p != tc.pattern || s != tc.syntax {
			t.Fatalf("round trip %q/%s -> %q -> %q/%s", tc.pattern, tc.syntax, text, p, s)
		}
	}
	if got := FormatConsole("/help/", Pattern); got != "%/help/" {
		t.Fatalf("FormatConsole(/help/, pattern) = %q, want %%/help/", got)
	}
}

// %/re/ and /re/ as simple patterns are the same rule and match the same text.
func TestPercentSlashIsTheSimplePatternSlash(t *testing.T) {
	a, err := Compile("/help/")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile("%/help/")
	if err != nil {
		t.Fatal(err)
	}
	if a.Regex != b.Regex || a.Regex != "/help/" {
		t.Fatalf("Compile(/help/) = %q, Compile(%%/help/) = %q, want both /help/", a.Regex, b.Regex)
	}
}

func TestSimplePatternEscapesAndDollarDigits(t *testing.T) {
	cases := []struct {
		src, re    string
		match, not []string
	}{
		// $ before a digit is text, not a variable.
		{src: "стоит $5", re: `стоит \x245`, match: []string{"стоит $5"}, not: []string{"стоит дорого", "стоит "}},
		{src: "%$name here", re: `\x24name here`, match: []string{"a $name here"}, not: []string{"a bob here"}},
		{src: "%^top", re: `\^top`, match: []string{"x ^top"}, not: []string{"top"}},
		{src: "^%^top", re: `^\^top`, match: []string{"^top"}, not: []string{"x ^top"}},
		{src: "cost 5%$", re: `cost 5\x24`, match: []string{"cost 5$ now"}, not: []string{"cost 5"}},
		{src: "50%%$", re: `50%$`, match: []string{"at 50%"}, not: []string{"50% left"}},
		{src: "$_x and $Имя", re: `$_x and $Имя`},
	}
	for _, tc := range cases {
		c, err := Compile(tc.src)
		if err != nil {
			t.Fatalf("Compile(%q): %v", tc.src, err)
		}
		if c.Regex != tc.re {
			t.Errorf("Compile(%q) = %q, want %q", tc.src, c.Regex, tc.re)
			continue
		}
		re := regexp.MustCompile(c.Regex)
		for _, s := range tc.match {
			if !re.MatchString(s) {
				t.Errorf("%q should match %q", tc.src, s)
			}
		}
		for _, s := range tc.not {
			if re.MatchString(s) {
				t.Errorf("%q should not match %q", tc.src, s)
			}
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{"": Regex, "regex": Regex, "Pattern": Pattern, " pattern ": Pattern} {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := Normalize("simple"); err == nil {
		t.Error("Normalize(simple) should fail")
	}
}

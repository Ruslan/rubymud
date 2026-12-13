package vm

import (
	"strings"
	"testing"

	"rubymud/go/internal/rulepattern"
	"rubymud/go/internal/storage"
)

func containsText(lines []string, part string) bool {
	for _, l := range lines {
		if strings.Contains(l, part) {
			return true
		}
	}
	return false
}

// A regexp rule saved before simple patterns existed (stored as regex, as
// migration 038 marks it) must survive an old script re-running the same
// console command with the regexp written bare: the rule keeps its syntax and
// keeps matching, the new command adds a separate simple-pattern rule, and the
// user is told so.
func TestConsoleRerunNeverFlipsAnExistingRegexRule(t *testing.T) {
	v, store := newStoreVM(t)
	const re = `^(\w+) tells you`

	hl := storage.NewHighlightRule()
	hl.ProfileID, hl.Pattern, hl.PatternSyntax, hl.FG, hl.Enabled = 1, re, rulepattern.Regex, "red", true
	if err := store.CreateHighlight(hl); err != nil {
		t.Fatal(err)
	}
	sub := storage.NewSubstituteRule()
	sub.ProfileID, sub.Pattern, sub.PatternSyntax, sub.Replacement, sub.Enabled = 1, re, rulepattern.Regex, "%1 whispers", true
	if err := store.CreateSubstitute(sub); err != nil {
		t.Fatal(err)
	}
	if err := v.Reload(); err != nil {
		t.Fatal(err)
	}

	for _, cmd := range []string{
		"#highlight {red} {" + re + "}",
		"#sub {" + re + "} {%1 whispers}",
	} {
		results := v.ProcessInputDetailed(cmd)
		if !containsText(visibleErrors(results), "already exists and is unchanged") {
			t.Fatalf("%s: no notice about the regexp rule it did not replace: %+v", cmd, results)
		}
	}

	hls, _ := store.ListHighlights(1)
	subs, _ := store.ListSubstitutes(1)
	if len(hls) != 2 || hls[0].Pattern != re || hls[0].PatternSyntax != rulepattern.Regex {
		t.Fatalf("highlights = %+v, want the regexp rule first and unchanged", hls)
	}
	if len(subs) != 2 || subs[0].PatternSyntax != rulepattern.Regex || subs[1].PatternSyntax != rulepattern.Pattern {
		t.Fatalf("substitutes = %+v, want the regexp rule unchanged plus a simple one", subs)
	}
	// The regexp still matches as before.
	if _, got, _ := v.ApplySubsAndCollectOverlays("Bob tells you hi", "Bob tells you hi"); got != "Bob whispers hi" {
		t.Fatalf("regexp substitution after the rerun gave %q", got)
	}

	// Re-running it again updates the simple rule; it does not pile up.
	v.ProcessInput("#highlight {blue} {" + re + "}")
	hls, _ = store.ListHighlights(1)
	if len(hls) != 2 || hls[0].FG != "red" || hls[1].FG != "blue" {
		t.Fatalf("highlights after a second rerun = %+v", hls)
	}
	// Written /re/, the command reaches the regexp rule.
	v.ProcessInput("#highlight {green} {/" + re + "/}")
	hls, _ = store.ListHighlights(1)
	if len(hls) != 2 || hls[0].FG != "green" || hls[0].PatternSyntax != rulepattern.Regex {
		t.Fatalf("highlights after /re/ = %+v", hls)
	}

	// #gag on an existing regexp gag, the same way.
	gag := storage.NewSubstituteRule()
	gag.ProfileID, gag.Pattern, gag.PatternSyntax, gag.IsGag, gag.Enabled = 1, `^A (rat|bat) squeaks`, rulepattern.Regex, true, true
	if err := store.CreateSubstitute(gag); err != nil {
		t.Fatal(err)
	}
	v.ProcessInput("#gag {^A (rat|bat) squeaks}")
	subs, _ = store.ListSubstitutes(1)
	regexGags := 0
	for _, s := range subs {
		if s.IsGag && s.Pattern == `^A (rat|bat) squeaks` && s.PatternSyntax == rulepattern.Regex {
			regexGags++
		}
	}
	if regexGags != 1 {
		t.Fatalf("the regexp gag was changed by a rerun: %+v", subs)
	}
}

// Triggers append; the same text in both syntaxes is two rules, and the
// un-commands remove them by the form they are named in.
func TestTriggerSameTextInBothSyntaxesAndUnaction(t *testing.T) {
	v, store := newStoreVM(t)
	const re = `^(\w+) tells you`
	tr := storage.NewTriggerRule()
	tr.ProfileID, tr.Pattern, tr.PatternSyntax, tr.Command, tr.Enabled = 1, re, rulepattern.Regex, "reply %1", true
	if err := store.CreateTrigger(tr); err != nil {
		t.Fatal(err)
	}
	if err := v.Reload(); err != nil {
		t.Fatal(err)
	}
	results := v.ProcessInputDetailed("#action {" + re + "} {reply %1}")
	if !containsText(visibleErrors(results), "a regexp rule {"+re+"} already exists and is unchanged") {
		t.Fatalf("no notice: %+v", results)
	}
	if got := firedCommands(v, "Bob tells you hi"); len(got) != 1 || got[0] != "reply Bob" {
		t.Fatalf("fired %q, want only the regexp trigger", got)
	}

	// /re/ names only the regexp rule.
	results = v.ProcessInputDetailed("#unaction {/" + re + "/}")
	if !containsText(echoTexts(results), "removed") {
		t.Fatalf("unaction /re/: %+v", results)
	}
	rules, _ := store.ListTriggers(1)
	if len(rules) != 1 || rules[0].PatternSyntax != rulepattern.Pattern {
		t.Fatalf("after #unaction /re/: %+v", rules)
	}
	// Bare text names the rule with that text in either syntax.
	v.ProcessInput("#action {/" + re + "/} {reply %1}")
	results = v.ProcessInputDetailed("#unaction {" + re + "}")
	if !containsText(echoTexts(results), "removed (2 rules)") {
		t.Fatalf("bare #unaction did not remove both: %+v", results)
	}
	if rules, _ := store.ListTriggers(1); len(rules) != 0 {
		t.Fatalf("left %+v", rules)
	}
}

func echoTexts(results []Result) []string {
	var out []string
	for _, r := range results {
		if r.Kind == ResultEcho {
			out = append(out, r.Text)
		}
	}
	return out
}

// An alias that calls itself: past the nesting limit a # statement is reported,
// never sent to the MUD, even an unknown one.
func TestRecursiveAliasNeverSendsAHashLine(t *testing.T) {
	v, _ := newStoreVM(t)
	v.ProcessInput("#alias {spin} {#wiat 1;spin}")
	results := v.ProcessInputDetailed("spin")
	for _, c := range commandTexts(results) {
		if strings.HasPrefix(strings.TrimSpace(c), "#") {
			t.Fatalf("sent %q to the MUD; all commands: %q", c, commandTexts(results))
		}
	}
	if !containsText(visibleErrors(results), "nest deeper than 10") {
		t.Fatalf("the depth limit was not reported: %q", visibleErrors(results))
	}

	v.ProcessInput("#alias {loop} {#showme hi;loop}")
	for _, c := range commandTexts(v.ProcessInputDetailed("loop")) {
		if strings.HasPrefix(c, "#") {
			t.Fatalf("a known # command past the limit was sent: %q", c)
		}
	}
}

// Un-commands take the braced text exactly (quotes inside stay) and say when
// nothing matched.
func TestUnCommandsParseBracesAndReportNotFound(t *testing.T) {
	v, store := newStoreVM(t)
	const p = `%1 говорит: '%2'`
	v.ProcessInput("#action {" + p + "} {reply %1}")
	v.ProcessInput("#highlight {red} {" + p + "}")
	v.ProcessInput("#sub {" + p + "} {%1: %2}")
	v.ProcessInput("#alias {q'x} {look}")
	v.ProcessInput("#var {target} {rat}")

	for _, cmd := range []string{
		"#unaction {" + p + "}",
		"#unhighlight {" + p + "}",
		"#unsub {" + p + "}",
		"#unalias {q'x}",
		"#unvar {target}",
	} {
		results := v.ProcessInputDetailed(cmd)
		if containsText(echoTexts(results), "not found") || !containsText(echoTexts(results), "removed") {
			t.Fatalf("%s: %q", cmd, echoTexts(results))
		}
	}
	trs, _ := store.ListTriggers(1)
	hls, _ := store.ListHighlights(1)
	subs, _ := store.ListSubstitutes(1)
	als, _ := store.ListAliases(1)
	if len(trs)+len(hls)+len(subs)+len(als) != 0 {
		t.Fatalf("left triggers %+v highlights %+v subs %+v aliases %+v", trs, hls, subs, als)
	}

	for _, cmd := range []string{
		"#unaction {nothing here}",
		"#unhighlight {nothing here}",
		"#unsub {nothing here}",
		"#unalias {nothing}",
		"#unvar {nothing}",
	} {
		results := v.ProcessInputDetailed(cmd)
		if !containsText(visibleErrors(results), "not found") || containsText(echoTexts(results), "removed") {
			t.Fatalf("%s: %q, want a visible not found", cmd, echoTexts(results))
		}
	}
	// Not found is visible from a script too.
	v.ProcessInput("#alias {clean} {#unaction {gone}}")
	if !containsText(visibleErrors(v.ProcessInputDetailed("clean")), "#unaction: {gone} not found") {
		t.Fatal("not found from an alias is hidden")
	}
}

func TestSimplePatternDollarDigitAndEscapes(t *testing.T) {
	v, _ := newStoreVM(t)
	v.ProcessInput("#var {name} {Bob}")
	v.ProcessInput("#action {стоит $5} {buy}")
	v.ProcessInput("#action {%$name here} {literal}")
	v.ProcessInput("#action {$name here} {var}")
	v.ProcessInput("#action {%^up} {caret}")
	v.ProcessInput("#action {pay 5%$} {dollar}")

	cases := map[string][]string{
		"стоит $5":     {"buy"},
		"стоит дорого": nil,
		"$name here":   {"literal"},
		"Bob here":     {"var"},
		"x ^up":        {"caret"},
		"up":           nil,
		"pay 5$ now":   {"dollar"},
	}
	for line, want := range cases {
		got := firedCommands(v, line)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%q fired %q, want %q", line, got, want)
		}
	}
}

// A simple pattern that looks like /re/ is listed as %/re/, and pasting the
// listing back makes the same rule.
func TestListingOfAnAmbiguousSimplePatternPastesBack(t *testing.T) {
	v, store := newStoreVM(t)
	tr := storage.NewTriggerRule()
	tr.ProfileID, tr.Pattern, tr.PatternSyntax, tr.Command, tr.Enabled = 1, "/w/", rulepattern.Pattern, "wear", true
	if err := store.CreateTrigger(tr); err != nil {
		t.Fatal(err)
	}
	if err := v.Reload(); err != nil {
		t.Fatal(err)
	}
	listing := echoTexts(v.ProcessInputDetailed("#action"))
	if len(listing) != 1 || listing[0] != "#action {%/w/} {wear} {default}" {
		t.Fatalf("listing = %q", listing)
	}
	v.ProcessInput(listing[0])
	rules, _ := store.ListTriggers(1)
	if len(rules) != 2 || rules[1].Pattern != "/w/" || rules[1].PatternSyntax != rulepattern.Pattern {
		t.Fatalf("pasted back as %+v", rules)
	}
	if got := firedCommands(v, "say /w/ now"); len(got) != 2 {
		t.Fatalf("fired %q, want both copies", got)
	}

	hl := storage.NewHighlightRule()
	hl.ProfileID, hl.Pattern, hl.PatternSyntax, hl.FG, hl.Enabled = 1, "/x/i", rulepattern.Pattern, "red", true
	if err := store.CreateHighlight(hl); err != nil {
		t.Fatal(err)
	}
	_ = v.Reload()
	hlListing := echoTexts(v.ProcessInputDetailed("#highlight"))
	if len(hlListing) != 1 || !strings.Contains(hlListing[0], "{%/x/i}") {
		t.Fatalf("highlight listing = %q", hlListing)
	}
	v.ProcessInput(hlListing[0])
	if hls, _ := store.ListHighlights(1); len(hls) != 1 {
		t.Fatalf("pasting the highlight listing made a second rule: %+v", hls)
	}
}

func TestMathCountsFromScratchAndRejectsOverflow(t *testing.T) {
	v, store := newStoreVM(t)
	for _, input := range []string{"#math {kills} {$kills + 1}", "#math {kills} {$kills + 1}"} {
		if errs := visibleErrors(v.ProcessInputDetailed(input)); len(errs) != 0 {
			t.Fatalf("%s: %q", input, errs)
		}
	}
	steps := map[string]string{
		"#math {f} {0.1 + 0.2}":                              "0.3",
		"#math {third} {1.0 / 3}":                            "0.333333333333",
		"#math {big} {2 * 4611686018427387903}":              "9223372036854775806",
		"#math {near} {9007199254740993 - 9007199254740992}": "1",
		"#math {neg} {-9223372036854775807 - 1}":             "-9223372036854775808",
	}
	for input := range steps {
		if errs := visibleErrors(v.ProcessInputDetailed(input)); len(errs) != 0 {
			t.Fatalf("%s: %q", input, errs)
		}
	}
	vars, _ := store.LoadVariables(1)
	if vars["kills"] != "2" {
		t.Fatalf("$kills = %q, want 2 (an unset variable counts from 0)", vars["kills"])
	}
	for input, want := range steps {
		name := strings.TrimSuffix(strings.TrimPrefix(strings.Fields(input)[1], "{"), "}")
		if vars[name] != want {
			t.Errorf("%s stored %q, want %q", input, vars[name], want)
		}
	}

	v.ProcessInput("#var {x} {7}")
	for _, input := range []string{
		"#math {x} {9223372036854775807 + 1}",
		"#math {x} {3037000500 * 3037000500}",
		"#math {x} {-9223372036854775807 - 2}",
		"#math {x} {max(9223372036854775807 + 1, 0)}",
	} {
		errs := visibleErrors(v.ProcessInputDetailed(input))
		if len(errs) != 1 || !strings.Contains(errs[0], "overflow") {
			t.Fatalf("%s: %q, want an overflow error", input, errs)
		}
	}
	if vars, _ := store.LoadVariables(1); vars["x"] != "7" {
		t.Fatalf("an overflowing #math changed $x to %q", vars["x"])
	}

	// #if keeps an unset variable "", so $hp < 50 cannot quietly pass.
	results := v.ProcessInputDetailed("#if {$unset < 50} {flee}")
	if cmds := commandTexts(results); len(cmds) != 0 || !containsText(echoTexts(results), "#if expression error") {
		t.Fatalf("#if with an unset variable sent %q, echoed %q; want an expression error", cmds, echoTexts(results))
	}
}

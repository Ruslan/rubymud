package vm

import (
	"strings"
	"testing"
	"time"

	"rubymud/go/internal/rulepattern"
	"rubymud/go/internal/storage"
)

func newStoreVM(t *testing.T) (*VM, *storage.Store) {
	t.Helper()
	store := newRuntimeTestStore(t)
	v := New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload(): %v", err)
	}
	return v, store
}

// firedCommands runs the triggers on a line and returns the commands they send,
// with their captures expanded the way the session expands them.
func firedCommands(v *VM, line string) []string {
	effects, _ := v.MatchTriggers(line)
	var out []string
	for _, e := range effects {
		out = append(out, ExpandCaptures(e.Command, e.Captures))
	}
	return out
}

func commandTexts(results []Result) []string {
	var out []string
	for _, r := range results {
		if r.Kind == ResultCommand {
			out = append(out, r.Text)
		}
	}
	return out
}

func visibleErrors(results []Result) []string {
	var out []string
	for _, r := range results {
		if r.Kind == ResultEcho && !r.IsInternal {
			out = append(out, r.Text)
		}
	}
	return out
}

func TestConsoleActionPlainPatternIsSimpleSyntax(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput("#action {%1 ударил %2} {помочь %1;пнуть %2}")

	rules, _ := store.ListTriggers(1)
	if len(rules) != 1 || rules[0].Pattern != "%1 ударил %2" || rules[0].PatternSyntax != rulepattern.Pattern {
		t.Fatalf("stored trigger = %+v, want the simple pattern as typed", rules)
	}
	// No anchors by default: the text may sit anywhere; the middle wildcard
	// is lazy and the last one takes the rest of the line.
	got := firedCommands(v, "Злой тролль ударил вас, а гоблин ударил его.")
	if len(got) != 1 || got[0] != "помочь Злой тролль;пнуть вас, а гоблин ударил его." {
		t.Fatalf("fired %q", got)
	}
	if got := firedCommands(v, "Тролль промахнулся."); len(got) != 0 {
		t.Fatalf("near miss fired %q", got)
	}
}

func TestConsolePatternEscapesRegexAndHonoursAnchors(t *testing.T) {
	v, _ := newStoreVM(t)
	v.ProcessInput("#action {^Вы получили (%d) монет.$} {say %1}")

	if got := firedCommands(v, "Вы получили (42) монет."); len(got) != 1 || got[0] != "say 42" {
		t.Fatalf("exact line fired %q", got)
	}
	for _, miss := range []string{
		"Вы получили (42) монет!",      // the dot is a literal dot
		"Вы получили 42 монет.",        // the parentheses are literal
		"Вы получили (много) монет.",   // %d wants digits
		"Тут: Вы получили (42) монет.", // ^ anchors the start
		"Вы получили (42) монет. Ещё",  // $ anchors the end
	} {
		if got := firedCommands(v, miss); len(got) != 0 {
			t.Fatalf("%q fired %q", miss, got)
		}
	}
}

func TestConsoleSlashRegexIsRegexSyntax(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput(`#action {/^(\w+) waves at you\.$/i} {wave %1}`)

	rules, _ := store.ListTriggers(1)
	if len(rules) != 1 || rules[0].Pattern != `(?i)^(\w+) waves at you\.$` || rules[0].PatternSyntax != rulepattern.Regex {
		t.Fatalf("stored trigger = %+v", rules)
	}
	if got := firedCommands(v, "BRAM WAVES AT YOU."); len(got) != 1 || got[0] != "wave BRAM" {
		t.Fatalf("fired %q", got)
	}
	if list := v.ProcessInput("#action"); len(list) != 1 || list[0] != `#action {/(?i)^(\w+) waves at you\.$/} {wave %1} {default}` {
		t.Fatalf("#action list = %q", list)
	}
	v.ProcessInput(`#unaction {/(?i)^(\w+) waves at you\.$/}`)
	if rules, _ := store.ListTriggers(1); len(rules) != 0 {
		t.Fatalf("#unaction with /re/ left %+v", rules)
	}
}

func TestPatternVariableIsMatchedLiterally(t *testing.T) {
	v, _ := newStoreVM(t)
	v.ProcessInput("#var {foe} {a.b}")
	v.ProcessInput("#action {^$foe hits %1} {flee %1}")
	if got := firedCommands(v, "a.b hits you hard"); len(got) != 1 || got[0] != "flee you hard" {
		t.Fatalf("fired %q", got)
	}
	if got := firedCommands(v, "axb hits you"); len(got) != 0 {
		t.Fatalf("the variable's dot matched any character: %q", got)
	}
	v.ProcessInput("#var {foe} {Ильза}")
	if got := firedCommands(v, "Ильза hits вас"); len(got) != 1 || got[0] != "flee вас" {
		t.Fatalf("after the variable changed, fired %q", got)
	}
}

func TestPatternCapturesBindByNumber(t *testing.T) {
	v, _ := newStoreVM(t)
	v.ProcessInput("#action {%2 ударил %1.} {say %1 от %2 (%0)}")
	if got := firedCommands(v, "Тролль ударил вас."); len(got) != 1 || got[0] != "say вас от Тролль (Тролль ударил вас.)" {
		t.Fatalf("fired %q", got)
	}
	v.ProcessInput("#unaction {%2 ударил %1.}")
	v.ProcessInput("#action {%w говорит: %1} {reply %2 %1}")
	if got := firedCommands(v, "Ильза говорит: привет всем"); len(got) != 1 || got[0] != "reply Ильза привет всем" {
		t.Fatalf("fired %q", got)
	}
}

func TestPatternSubstitutionGagAndHighlight(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput("#sub {%1 arrives from the %2.} {%2: %1 comes in.}")
	v.ProcessInput("#gag {^A rat (squeaks)}")
	v.ProcessInput("#highlight {red} {(%d)}")

	subs, _ := store.ListSubstitutes(1)
	for _, s := range subs {
		if s.PatternSyntax != rulepattern.Pattern {
			t.Fatalf("console #sub/#gag stored %+v, want pattern syntax", s)
		}
	}
	_, plain, _ := v.ApplySubsAndCollectOverlays("Bram arrives from the north.", "Bram arrives from the north.")
	if plain != "north: Bram comes in." {
		t.Fatalf("substituted = %q", plain)
	}
	if _, gagged := v.CheckGag("A rat (squeaks) loudly"); !gagged {
		t.Fatal("gag with literal parentheses did not hide its line")
	}
	if _, gagged := v.CheckGag("A rat squeaks"); gagged {
		t.Fatal("gag parentheses acted as a regexp group")
	}
	got := v.ApplyHighlights("HP (42) left")
	if got == "HP (42) left" || stripANSIFromVM(got) != "HP (42) left" {
		t.Fatalf("highlight = %q", got)
	}
	if got := v.ApplyHighlights("HP 42 left"); got != "HP 42 left" {
		t.Fatalf("highlight without the literal parentheses = %q", got)
	}
}

func TestConsoleBadSimplePatternIsRejected(t *testing.T) {
	v, store := newStoreVM(t)
	results := v.ProcessInputDetailed("#action {%1 и %1} {say twice}")
	if errs := visibleErrors(results); len(errs) != 1 || !strings.Contains(errs[0], "used twice") {
		t.Fatalf("results = %+v, want one visible error", results)
	}
	if rules, _ := store.ListTriggers(1); len(rules) != 0 {
		t.Fatalf("a bad pattern was saved: %+v", rules)
	}
}

func TestActionArgumentOrderFollowsJMC(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput("#action {alpha} {a} {3} {combat}")
	v.ProcessInput("#action {beta} {b} {combat}")
	v.ProcessInput("#action {gamma} {c} {loot} {button}")
	v.ProcessInput("#action {delta} {d} {2} {loot} {button}")
	v.ProcessInput("#action {epsilon} {e} {7} {button}")
	v.ProcessInput("#action {zeta} {z} {0}")

	want := map[string]struct {
		priority int
		group    string
		button   bool
	}{
		"alpha":   {3, "combat", false},
		"beta":    {5, "combat", false},
		"gamma":   {5, "loot", true},
		"delta":   {2, "loot", true},
		"epsilon": {7, "default", true},
		"zeta":    {0, "default", false},
	}
	rules, _ := store.ListTriggers(1)
	if len(rules) != len(want) {
		t.Fatalf("stored %d triggers, want %d: %+v", len(rules), len(want), rules)
	}
	for _, r := range rules {
		w := want[r.Pattern]
		if r.Priority != w.priority || r.GroupName != w.group || r.IsButton != w.button {
			t.Errorf("%s: priority %d group %q button %v; want %+v", r.Pattern, r.Priority, r.GroupName, r.IsButton, w)
		}
	}
}

func TestTriggerPriorityOrdersMatching(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput("#action {gate} {first made}")
	v.ProcessInput("#action {gate} {urgent} {1}")
	v.ProcessInput("#action {gate} {late} {9}")
	if got := firedCommands(v, "The gate opens."); strings.Join(got, ",") != "urgent,first made,late" {
		t.Fatalf("fired in order %q", got)
	}
	// Settings lists them in the order they are checked.
	rules, _ := store.ListTriggers(1)
	if rules[0].Command != "urgent" || rules[2].Command != "late" {
		t.Fatalf("ListTriggers order = %+v", rules)
	}
}

func TestGroupCommandSwitchesRulesInTheRunningVM(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput("#action {orc} {kill orc} {combat}")
	v.ProcessInput("#highlight {red} {orc} {combat}")
	v.ProcessInput("#alias {k} {kill %1}")
	if got := firedCommands(v, "An orc."); len(got) != 1 {
		t.Fatalf("before #group off fired %q", got)
	}

	results := v.ProcessInputDetailed("#group {off} {combat}")
	if len(visibleErrors(results)) != 0 || len(results) != 1 || !strings.Contains(results[0].Text, "2 rules") {
		t.Fatalf("#group off results = %+v", results)
	}
	if got := firedCommands(v, "An orc."); len(got) != 0 {
		t.Fatalf("#group off left the trigger firing: %q", got)
	}
	if got := v.ApplyHighlights("An orc."); got != "An orc." {
		t.Fatalf("#group off left the highlight on: %q", got)
	}
	// The stored flag is the one Settings shows.
	rules, _ := store.ListTriggers(1)
	if rules[0].Enabled {
		t.Fatal("#group off did not store the disabled flag")
	}
	// Other groups are untouched.
	if got := commandTexts(v.ProcessInputDetailed("k rat")); len(got) != 1 || got[0] != "kill rat" {
		t.Fatalf("alias in group default = %q", got)
	}
	if list := v.ProcessInput("#group"); !strings.Contains(strings.Join(list, "\n"), "#group {combat}: off, 2 rules") {
		t.Fatalf("#group list = %q", list)
	}

	v.ProcessInput("#group on combat")
	if got := firedCommands(v, "An orc."); len(got) != 1 {
		t.Fatalf("#group on did not restore the trigger: %q", got)
	}

	if errs := visibleErrors(v.ProcessInputDetailed("#group {off} {nosuch}")); len(errs) != 1 {
		t.Fatalf("#group off for an empty group: %q", errs)
	}
	if errs := visibleErrors(v.ProcessInputDetailed("#group {flip} {combat}")); len(errs) != 1 {
		t.Fatalf("#group with a bad action: %q", errs)
	}
}

// A trigger can switch its own group off, the usual "fire once" idiom.
func TestGroupOffFromATrigger(t *testing.T) {
	v, _ := newStoreVM(t)
	v.ProcessInput("#action {^You feel hungry} {eat;#group off food} {food}")
	effects, _ := v.MatchTriggers("You feel hungry.")
	if len(effects) != 1 {
		t.Fatalf("effects = %+v", effects)
	}
	if got := commandTexts(v.ProcessInputWithCaptures(effects[0].Command, effects[0].Captures)); len(got) != 1 || got[0] != "eat" {
		t.Fatalf("trigger sent %q", got)
	}
	if got := firedCommands(v, "You feel hungry."); len(got) != 0 {
		t.Fatalf("trigger still fires after switching its group off: %q", got)
	}
}

func TestUnknownHashCommandIsALocalError(t *testing.T) {
	v, _ := newStoreVM(t)
	for _, input := range []string{"#foo", "#wait 2", "#grop off x", "#act2 {x} {y}"} {
		results := v.ProcessInputDetailed(input)
		if cmds := commandTexts(results); len(cmds) != 0 {
			t.Fatalf("%q sent %q to the MUD", input, cmds)
		}
		if errs := visibleErrors(results); len(errs) != 1 || !strings.Contains(errs[0], "unknown command") {
			t.Fatalf("%q results = %+v, want one visible error", input, results)
		}
	}
	// From a trigger or an alias the error is visible too, and the rest of the
	// statement list still runs.
	results := v.ProcessInputWithCaptures("#bogus %1;say %1", []string{"x", "hi"})
	if cmds := commandTexts(results); len(cmds) != 1 || cmds[0] != "say hi" {
		t.Fatalf("trigger commands = %q", cmds)
	}
	if errs := visibleErrors(results); len(errs) != 1 {
		t.Fatalf("trigger errors = %q", errs)
	}
}

func TestSendSendsALiteralHashLine(t *testing.T) {
	v, _ := newStoreVM(t)
	v.ProcessInput("#var {who} {Bram}")
	if got := commandTexts(v.ProcessInputDetailed("#send {#tell $who hi}")); len(got) != 1 || got[0] != "#tell Bram hi" {
		t.Fatalf("#send = %q", got)
	}
	v.ProcessInput("#alias {n} {north}")
	if got := commandTexts(v.ProcessInputDetailed("#send n")); len(got) != 1 || got[0] != "n" {
		t.Fatalf("#send expanded an alias: %q", got)
	}
}

func TestMathStoresComputedVariables(t *testing.T) {
	v, store := newStoreVM(t)
	steps := []struct {
		input string
		name  string
		want  string
	}{
		{"#math {hp} {10 + 5}", "hp", "15"},
		{"#math {hp} {$hp * 2 - 1}", "hp", "29"},
		{"#math {half} {7 / 2}", "half", "3.5"},
		{"#math {whole} {6 / 2}", "whole", "3"},
		{"#math {pct} {int($hp * 100 / 40)}", "pct", "72"},
		{"#math {left} {$hp % 4}", "left", "1"},
		{"#math {low} {$hp < 30}", "low", "1"},
		{"#math {label} {\"hp=\" + \"ok\"}", "label", "hp=ok"},
		{"#math cnt 1 + 2 + 3", "cnt", "6"},
		{"#math {cnt} {$cnt + 0.25}", "cnt", "6.25"},
	}
	for _, step := range steps {
		results := v.ProcessInputDetailed(step.input)
		if errs := visibleErrors(results); len(errs) != 0 {
			t.Fatalf("%s: %q", step.input, errs)
		}
		if !hasVariableChangedResult(results) {
			t.Fatalf("%s: no VariablesChanged result, the UI would not hear of it", step.input)
		}
		vars, _ := store.LoadVariables(1)
		if vars[step.name] != step.want {
			t.Fatalf("%s: stored $%s = %q, want %q", step.input, step.name, vars[step.name], step.want)
		}
	}
	// A computed variable is used in a sent command.
	if got := commandTexts(v.ProcessInputDetailed("say $hp left")); got[0] != "say 29 left" {
		t.Fatalf("sent %q", got)
	}
}

func TestMathUsesTriggerCaptures(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput("#var {gold} {10}")
	v.ProcessInput("#action {You get %d coins} {#math {gold} {$gold + %1};say total $gold}")
	effects, _ := v.MatchTriggers("You get 32 coins.")
	if len(effects) != 1 {
		t.Fatalf("effects = %+v", effects)
	}
	if got := commandTexts(v.ProcessInputWithCaptures(effects[0].Command, effects[0].Captures)); len(got) != 1 || got[0] != "say total 42" {
		t.Fatalf("sent %q", got)
	}
	if vars, _ := store.LoadVariables(1); vars["gold"] != "42" {
		t.Fatalf("$gold = %q", vars["gold"])
	}
}

func TestMathErrorsAreLocalAndQuick(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput("#var {x} {1}")
	for _, input := range []string{
		"#math {x} {1 / 0}",
		"#math {x} {1 +}",
		"#math {x} {len(\"abc\")}",
		"#math {x} {1..100000000}",
		"#math {x} {$x | 2}",
		"#math {x} {" + strings.Repeat("1+", 1500) + "1}",
		"#math {} {1}",
		"#math {x}",
		"#math {x} {1} {2}",
	} {
		start := time.Now()
		results := v.ProcessInputDetailed(input)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("%.40q took %v", input, elapsed)
		}
		if errs := visibleErrors(results); len(errs) != 1 {
			t.Fatalf("%.40q: results %+v, want one visible error", input, results)
		}
		if cmds := commandTexts(results); len(cmds) != 0 {
			t.Fatalf("%.40q sent %q", input, cmds)
		}
	}
	if vars, _ := store.LoadVariables(1); vars["x"] != "1" {
		t.Fatalf("a failed #math changed $x to %q", vars["x"])
	}
	// The rest of the line still runs after a failed #math.
	results := v.ProcessInputDetailed("#math {x} {1 / 0};say x is $x")
	if cmds := commandTexts(results); len(cmds) != 1 || cmds[0] != "say x is 1" {
		t.Fatalf("after a failed #math the line sent %q, want [say x is 1]", cmds)
	}
}

func TestStropStringOperations(t *testing.T) {
	v, store := newStoreVM(t)
	v.ProcessInput("#var {name} {Ильза Тёмная}")
	steps := []struct {
		input string
		name  string
		want  string
	}{
		{"#strop {n} {$name} {len}", "n", "12"},
		{"#strop {u} {$name} {upper}", "u", "ИЛЬЗА ТЁМНАЯ"},
		{"#strop {l} {$name} {lower}", "l", "ильза тёмная"},
		{"#strop {s} {$name} {substr} {7} {3}", "s", "Тём"},
		{"#strop {s} {$name} {substr} {7}", "s", "Тёмная"},
		{"#strop {s} {$name} {substr} {40}", "s", ""},
		{"#strop {i} {$name} {index} {Тём}", "i", "7"},
		{"#strop {i} {$name} {index} {тём}", "i", "0"},
		{"#strop {c} {$name} {contains} {ьза}", "c", "1"},
		{"#strop {c} {$name} {contains} {Bram}", "c", "0"},
		{"#strop {t} {  пробелы  } {trim}", "t", "пробелы"},
		{"#strop {j} {$name} {concat} {!}", "j", "Ильза Тёмная!"},
		{"#strop {r} {а-а-а} {replace} {а} {о}", "r", "о-о-о"},
	}
	for _, step := range steps {
		results := v.ProcessInputDetailed(step.input)
		if errs := visibleErrors(results); len(errs) != 0 {
			t.Fatalf("%s: %q", step.input, errs)
		}
		vars, _ := store.LoadVariables(1)
		if vars[step.name] != step.want {
			t.Fatalf("%s: $%s = %q, want %q", step.input, step.name, vars[step.name], step.want)
		}
	}
	for _, bad := range []string{
		"#strop {x} {abc} {reverse}",
		"#strop {x} {abc}",
		"#strop {x} {abc} {substr} {0}",
		"#strop {x} {abc} {len} {extra}",
		"#strop {} {abc} {len}",
	} {
		if errs := visibleErrors(v.ProcessInputDetailed(bad)); len(errs) != 1 {
			t.Fatalf("%s: errors %q, want one", bad, errs)
		}
	}
}

func hasVariableChangedResult(results []Result) bool {
	for _, r := range results {
		if r.VariablesChanged {
			return true
		}
	}
	return false
}

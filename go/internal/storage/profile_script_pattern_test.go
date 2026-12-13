package storage

import (
	"strings"
	"testing"

	"rubymud/go/internal/rulepattern"
)

// Export then import keeps each rule's syntax, the trigger priority and the
// enabled flag (which #group switches).
func TestProfileScriptRoundTripsPatternSyntaxAndPriority(t *testing.T) {
	s := newProfileTestStore(t)
	p, err := s.CreateProfile("Syntaxes", "")
	if err != nil {
		t.Fatal(err)
	}
	mustCreate := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	trig := func(pattern, syntax string, priority int, enabled bool) TriggerRule {
		r := NewTriggerRule()
		r.ProfileID, r.Pattern, r.PatternSyntax, r.Priority, r.Enabled, r.Command = p.ID, pattern, syntax, priority, enabled, "cmd "+pattern
		return r
	}
	mustCreate(s.CreateTrigger(trig(`^(\w+) waves$`, rulepattern.Regex, 5, true)))
	mustCreate(s.CreateTrigger(trig(`%1 ударил %2`, rulepattern.Pattern, 2, true)))
	mustCreate(s.CreateTrigger(trig(`/help/`, rulepattern.Pattern, 0, false)))
	mustCreate(s.CreateTrigger(trig(`(?i)a/b`, rulepattern.Regex, 9, true)))
	sub := NewSubstituteRule()
	sub.ProfileID, sub.Pattern, sub.PatternSyntax, sub.Replacement = p.ID, "%1 arrives", rulepattern.Pattern, "%1 comes"
	mustCreate(s.CreateSubstitute(sub))
	gag := NewSubstituteRule()
	gag.ProfileID, gag.Pattern, gag.IsGag = p.ID, `^A rat .*`, true
	mustCreate(s.CreateSubstitute(gag))
	hl := NewHighlightRule()
	hl.ProfileID, hl.Pattern, hl.PatternSyntax, hl.FG, hl.Enabled = p.ID, "(%d)", rulepattern.Pattern, "red", false
	mustCreate(s.CreateHighlight(hl))

	exported, err := s.ExportProfileScript(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`#nop rubymud:profile {"exported":`,
		`#action {/^(\w+) waves$/} {cmd ^(\w+) waves$}`,
		`#action {%1 ударил %2} {cmd %1 ударил %2} {2}`,
		`#action {%/help/} {cmd /help/} {0}`,
		`#action {/(?i)a/b/} {cmd (?i)a/b} {9}`,
		`#sub {%1 arrives} {%1 comes}`,
		`#gag {/^A rat .*/}`,
		`#highlight {red} {(%d)}`,
	} {
		if !strings.Contains(exported, line) {
			t.Errorf("export lacks %q:\n%s", line, exported)
		}
	}
	if !strings.Contains(exported, `"version":"2"`) {
		t.Errorf("export is not version 2:\n%s", exported)
	}

	ps, err := ParseProfileScript(exported)
	if err != nil {
		t.Fatal(err)
	}
	ps.Name = "Syntaxes copy"
	copyProfile, err := s.ImportProfileScript(ps)
	if err != nil {
		t.Fatal(err)
	}
	type key struct{ pattern, syntax string }
	original, _ := s.ListTriggers(p.ID)
	imported, _ := s.ListTriggers(copyProfile.ID)
	if len(original) != len(imported) {
		t.Fatalf("imported %d triggers, want %d", len(imported), len(original))
	}
	for i := range original {
		o, c := original[i], imported[i]
		if (key{o.Pattern, o.PatternSyntax}) != (key{c.Pattern, c.PatternSyntax}) || o.Priority != c.Priority || o.Enabled != c.Enabled || o.Command != c.Command {
			t.Errorf("trigger %d round trip: %+v -> %+v", i, o, c)
		}
	}
	subs, _ := s.ListSubstitutes(copyProfile.ID)
	if len(subs) != 2 || subs[0].PatternSyntax != rulepattern.Pattern || subs[1].Pattern != `^A rat .*` || subs[1].PatternSyntax != rulepattern.Regex {
		t.Errorf("subs round trip = %+v", subs)
	}
	hls, _ := s.ListHighlights(copyProfile.ID)
	if len(hls) != 1 || hls[0].Pattern != "(%d)" || hls[0].PatternSyntax != rulepattern.Pattern || hls[0].Enabled {
		t.Errorf("highlight round trip = %+v", hls)
	}
}

// A version 1 export wrote every pattern as a bare regexp: it must import as
// regexps, not be reread as simple patterns.
func TestProfileScriptVersion1ImportsBarePatternsAsRegexps(t *testing.T) {
	script := `#nop Profile: Old
#nop rubymud:profile {"exported":"2026-05-01T00:00:00Z","version":"1"}

#action {^(\w+) waves at you\.$} {wave %1}
#sub {^(\w+) arrives\.$} {%1 comes in.}
#gag {^A rat}
#nop rubymud:rule {"bold":true,"bg":""}
#highlight {red} {Al.rm}
`
	ps, err := ParseProfileScript(script)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps.Triggers) != 1 || ps.Triggers[0].Pattern != `^(\w+) waves at you\.$` || ps.Triggers[0].PatternSyntax != rulepattern.Regex || ps.Triggers[0].Priority != DefaultTriggerPriority {
		t.Fatalf("triggers = %+v", ps.Triggers)
	}
	for _, sub := range ps.Substitutes {
		if sub.PatternSyntax != rulepattern.Regex {
			t.Fatalf("sub = %+v", sub)
		}
	}
	if ps.Highlights[0].PatternSyntax != rulepattern.Regex || ps.Highlights[0].Pattern != "Al.rm" {
		t.Fatalf("highlight = %+v", ps.Highlights[0])
	}
}

// A script without the rubymud header (JMC, TinTin++, hand-written) reads bare
// patterns as simple patterns and /re/ as regexps, in JMC's argument order.
func TestProfileScriptForeignScriptUsesConsoleSyntax(t *testing.T) {
	script := `#action {%1 ударил вас} {бежать} {3} {бой}
#action {/^(\w+) waves$/i} {wave %1} {5} {social}
#action {^Голод} {есть} {еда}
#action {^Жажда} {пить} {еда} {button}
#highlight {red} {%1 умер}
`
	ps, err := ParseProfileScript(script)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		pattern, syntax, group string
		priority               int
		button                 bool
	}{
		{"%1 ударил вас", rulepattern.Pattern, "бой", 3, false},
		{`(?i)^(\w+) waves$`, rulepattern.Regex, "social", 5, false},
		{"^Голод", rulepattern.Pattern, "еда", 5, false},
		{"^Жажда", rulepattern.Pattern, "еда", 5, true},
	}
	if len(ps.Triggers) != len(want) {
		t.Fatalf("triggers = %+v", ps.Triggers)
	}
	for i, w := range want {
		got := ps.Triggers[i]
		if got.Pattern != w.pattern || got.PatternSyntax != w.syntax || got.GroupName != w.group || got.Priority != w.priority || got.IsButton != w.button {
			t.Errorf("trigger %d = %+v, want %+v", i, got, w)
		}
	}
	if ps.Highlights[0].PatternSyntax != rulepattern.Pattern {
		t.Errorf("highlight = %+v", ps.Highlights[0])
	}
}

func TestActionArgs(t *testing.T) {
	cases := []struct {
		args     []string
		priority int
		group    string
		button   bool
	}{
		{nil, 5, "", false},
		{[]string{"combat"}, 5, "combat", false},
		{[]string{"combat", "button"}, 5, "combat", true},
		{[]string{"3"}, 3, "", false},
		{[]string{"3", "combat"}, 3, "combat", false},
		{[]string{"3", "combat", "button"}, 3, "combat", true},
		{[]string{"3", "button"}, 3, "", true},
		{[]string{"0", "", ""}, 0, "", false},
		{[]string{"5x"}, 5, "5x", false},
	}
	for _, tc := range cases {
		p, g, b := ActionArgs(tc.args...)
		if p != tc.priority || g != tc.group || b != tc.button {
			t.Errorf("ActionArgs(%q) = %d, %q, %v; want %d, %q, %v", tc.args, p, g, b, tc.priority, tc.group, tc.button)
		}
	}
}

func TestSetGroupEnabledForProfilesCountsAndScopes(t *testing.T) {
	s := newProfileTestStore(t)
	a, _ := s.CreateProfile("A", "")
	b, _ := s.CreateProfile("B", "")
	other, _ := s.CreateProfile("Other", "")
	for _, pid := range []int64{a.ID, b.ID, other.ID} {
		if err := s.SaveTrigger(pid, "x", "y", false, "combat"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveAlias(a.ID, "k", "kill", true, "combat"); err != nil {
		t.Fatal(err)
	}
	n, err := s.SetGroupEnabledForProfiles([]int64{a.ID, b.ID}, "combat", false)
	if err != nil || n != 3 {
		t.Fatalf("SetGroupEnabledForProfiles = %d, %v; want 3 rules", n, err)
	}
	groups, _ := s.ListGroupsForProfiles([]int64{a.ID, b.ID})
	if len(groups) != 1 || groups[0].DisabledCount != 3 || groups[0].EnabledCount != 0 {
		t.Fatalf("groups = %+v", groups)
	}
	if rules, _ := s.ListTriggers(other.ID); !rules[0].Enabled {
		t.Fatal("a profile outside the session was switched off")
	}
}

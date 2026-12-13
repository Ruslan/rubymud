package vm

import (
	"strings"
	"testing"

	"rubymud/go/internal/storage"
)

// A pattern typed at the console keeps its $var template, as the same rule
// made in Settings does (docs/agents/vm.md, Pattern Template Matchers): the
// highlight follows the variable instead of freezing its value at the time
// the rule was typed.
func TestHighlightCommandStoresVariablePatternTemplate(t *testing.T) {
	store := newRuntimeTestStore(t)
	v := New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload(): %v", err)
	}
	v.ProcessInput("#var {foe} {ogre}")
	v.ProcessInput("#highlight {red} {$foe}")

	rules, err := store.ListHighlights(1)
	if err != nil {
		t.Fatalf("ListHighlights: %v", err)
	}
	if len(rules) != 1 || rules[0].Pattern != "$foe" {
		t.Fatalf("stored highlights = %+v, want one with pattern $foe", rules)
	}

	v.ProcessInput("#var {foe} {troll}")
	got := v.ApplyHighlights("troll and ogre")
	if !strings.Contains(got, "\x1b[31mtroll\x1b[0m") || strings.Contains(got, "\x1b[31mogre") {
		t.Fatalf("highlight did not follow $foe to troll: %q", got)
	}
}

func TestHighlightCommandStillExpandsVariablesInColorAndGroup(t *testing.T) {
	store := newRuntimeTestStore(t)
	v := New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload(): %v", err)
	}
	v.ProcessInput("#var {hue} {red}")
	v.ProcessInput("#var {set} {alerts}")
	v.ProcessInput("#highlight {$hue} {danger} {$set}")

	rules, err := store.ListHighlights(1)
	if err != nil {
		t.Fatalf("ListHighlights: %v", err)
	}
	if len(rules) != 1 || rules[0].FG != "red" || rules[0].GroupName != "alerts" || rules[0].Pattern != "danger" {
		t.Fatalf("stored highlights = %+v, want red danger in alerts", rules)
	}
}

// #unaction and #unhighlight name a rule by its stored pattern; with the $var
// expanded first they named a pattern that does not exist and removed nothing.
func TestUnactionRemovesVariablePatternTrigger(t *testing.T) {
	store := newRuntimeTestStore(t)
	v := New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload(): %v", err)
	}
	v.ProcessInput("#var {foe} {ogre}")
	v.ProcessInput(`#action {/^$foe blocks the way\.$/} {kick $foe}`)
	if effects, _ := v.MatchTriggers("ogre blocks the way."); len(effects) != 1 || effects[0].Command != "kick $foe" {
		t.Fatalf("trigger before #unaction: %+v", effects)
	}

	v.ProcessInput(`#unaction {/^$foe blocks the way\.$/}`)
	if effects, _ := v.MatchTriggers("ogre blocks the way."); len(effects) != 0 {
		t.Fatalf("trigger still fires after #unaction: %+v", effects)
	}
}

func TestUnhighlightRemovesVariablePatternHighlight(t *testing.T) {
	store := newRuntimeTestStore(t)
	v := New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload(): %v", err)
	}
	v.ProcessInput("#var {foe} {ogre}")
	if err := store.SaveHighlight(1, storage.HighlightRule{Pattern: "$foe", FG: "red", Enabled: true, GroupName: "default"}); err != nil {
		t.Fatalf("SaveHighlight: %v", err)
	}
	v.ProcessInput("#unhighlight {$foe}")

	rules, err := store.ListHighlights(1)
	if err != nil {
		t.Fatalf("ListHighlights: %v", err)
	}
	if len(rules) != 0 {
		t.Fatalf("highlights after #unhighlight = %+v, want none", rules)
	}
}

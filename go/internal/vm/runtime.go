package vm

import (
	"log"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"rubymud/go/internal/storage"
)

func New(store *storage.Store, sessionID int64) *VM {
	v := &VM{
		store:              store,
		sessionID:          sessionID,
		variables:          make(map[string]string),
		varPattern:         regexp.MustCompile(`\$([\p{L}\p{N}_]+)`),
		rulesVersion:       1,
		loadedRulesVersion: 0,
	}

	if runtime.GOOS == "darwin" {
		v.ttsFn = func(text string) {
			go func() { _ = exec.Command("say", text).Run() }()
		}
	} else {
		v.ttsFn = func(string) {}
	}

	return v
}

// SetLocation sets the timezone used to expand $DATE/$TIME/$HOUR/$MINUTE/$SECOND.
// A nil location resets the VM to UTC.
func (v *VM) SetLocation(loc *time.Location) {
	if loc == nil {
		loc = time.UTC
	}
	v.loc.Store(loc)
}

// location returns the VM's configured timezone, defaulting to UTC.
func (v *VM) location() *time.Location {
	if loc := v.loc.Load(); loc != nil {
		return loc
	}
	return time.UTC
}

// Location returns the VM's configured timezone (defaulting to UTC).
func (v *VM) Location() *time.Location {
	return v.location()
}

func (v *VM) SetTimerControl(tc TimerControl) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.timerCtrl = tc
}

func (v *VM) SetTTS(fn func(string)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ttsFn = fn
	v.ttsCustom = true
}

func (v *VM) primaryProfileID() int64 {
	if v.store == nil {
		return 0
	}
	id, _ := v.store.GetPrimaryProfileID(v.sessionID)
	return id
}

func (v *VM) Reload() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.reloadLocked()
}

func (v *VM) reloadLocked() error {
	if v.store == nil {
		return nil
	}

	profileIDs, err := v.store.GetOrderedProfileIDs(v.sessionID)
	if err != nil {
		return err
	}

	allAliases, err := v.store.LoadAliasesForProfiles(profileIDs)
	if err != nil {
		return err
	}
	aliasesByProfile := make(map[int64][]storage.AliasRule)
	for _, a := range allAliases {
		aliasesByProfile[a.ProfileID] = append(aliasesByProfile[a.ProfileID], a)
	}
	var mergedAliases []storage.AliasRule
	seenAliasNames := make(map[string]bool)
	for _, pid := range profileIDs {
		for _, a := range aliasesByProfile[pid] {
			if !seenAliasNames[a.Name] {
				mergedAliases = append(mergedAliases, a)
				seenAliasNames[a.Name] = true
			}
		}
	}
	v.aliases = mergedAliases

	variables, err := v.store.LoadVariables(v.sessionID)
	if err != nil {
		return err
	}
	v.variables = variables
	v.publishVariablesLocked()

	allTriggers, err := v.store.LoadTriggersForProfiles(profileIDs)
	if err != nil {
		return err
	}
	triggersByProfile := make(map[int64][]storage.TriggerRule)
	for _, t := range allTriggers {
		triggersByProfile[t.ProfileID] = append(triggersByProfile[t.ProfileID], t)
	}
	var mergedTriggers []storage.TriggerRule
	for _, pid := range profileIDs {
		mergedTriggers = append(mergedTriggers, triggersByProfile[pid]...)
	}
	storage.SortTriggersByPriority(mergedTriggers)
	v.triggers = mergedTriggers

	allHighlights, err := v.store.LoadHighlightsForProfiles(profileIDs)
	if err != nil {
		return err
	}
	highlightsByProfile := make(map[int64][]storage.HighlightRule)
	for _, h := range allHighlights {
		highlightsByProfile[h.ProfileID] = append(highlightsByProfile[h.ProfileID], h)
	}
	var mergedHighlights []storage.HighlightRule
	for _, pid := range profileIDs {
		mergedHighlights = append(mergedHighlights, highlightsByProfile[pid]...)
	}
	v.highlights = mergedHighlights

	allSubstitutes, err := v.store.LoadSubstitutesForProfiles(profileIDs)
	if err != nil {
		return err
	}
	substitutesByProfile := make(map[int64][]storage.SubstituteRule)
	for _, sub := range allSubstitutes {
		substitutesByProfile[sub.ProfileID] = append(substitutesByProfile[sub.ProfileID], sub)
	}
	var mergedSubstitutes []storage.SubstituteRule
	for _, pid := range profileIDs {
		mergedSubstitutes = append(mergedSubstitutes, substitutesByProfile[pid]...)
	}
	v.substitutes = mergedSubstitutes

	return nil
}

// ReloadFromStore reloads raw rules from the backing store and rebuilds all
// compiled caches so that external/UI edits are visible immediately.
func (v *VM) ReloadFromStore() error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.store == nil {
		return nil
	}
	if err := v.reloadLocked(); err != nil {
		return err
	}
	v.loadedRulesVersion = v.rulesVersion
	v.rebuildCaches()
	return nil
}

func (v *VM) ensureFresh() {
	if v.rulesVersion == v.loadedRulesVersion {
		return
	}
	if v.store != nil {
		if err := v.reloadLocked(); err != nil {
			// Runtime must continue operating even if refresh fails.
			log.Printf("vm reload error: %v", err)
			return
		}
	}
	v.loadedRulesVersion = v.rulesVersion
	v.rebuildCaches()
}

func (v *VM) rebuildCaches() {
	matcherCache := make(map[string]*regexp.Regexp)

	v.compiledTriggers = v.compiledTriggers[:0]
	for i := range v.triggers {
		t := &v.triggers[i]
		ct := compiledTrigger{
			rule:    *t,
			matcher: v.compileMatcherTemplate(t.Pattern, t.PatternSyntax, matcherCache),
		}
		v.compiledTriggers = append(v.compiledTriggers, ct)
	}

	v.compiledHighlights = make([]compiledHighlight, 0, len(v.highlights))
	for i := range v.highlights {
		h := &v.highlights[i]
		style := effectiveHighlightStyle(highlightRuleToTextStyle(h))
		ch := compiledHighlight{
			rule:    *h,
			ansi:    highlightANSI(style),
			style:   style,
			matcher: v.compileMatcherTemplate(h.Pattern, h.PatternSyntax, matcherCache),
		}
		v.compiledHighlights = append(v.compiledHighlights, ch)
	}

	v.compiledSubstitutes = make([]compiledSubstitute, 0, len(v.substitutes))
	for i := range v.substitutes {
		sub := &v.substitutes[i]
		cs := compiledSubstitute{
			rule:    *sub,
			matcher: v.compileMatcherTemplate(sub.Pattern, sub.PatternSyntax, matcherCache),
		}
		v.compiledSubstitutes = append(v.compiledSubstitutes, cs)
	}
}

func (v *VM) Aliases() []storage.AliasRule {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]storage.AliasRule, len(v.aliases))
	copy(out, v.aliases)
	return out
}

// SetVariable sets a session variable the way #variable does (persisted, the
// $var matchers rebuilt). Lua's setVar uses it.
func (v *VM) SetVariable(name, value string) error {
	name = strings.TrimSpace(name)
	if err := storage.ValidateVariableName(name); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ensureFresh()
	return v.storeVariable(name, value)
}

// setVariableLocked records a variable the store has just saved and publishes
// it at once: the reload that follows may fail (it loads other rules first),
// and a saved value must still be what Variable and $name read. Caller holds mu.
func (v *VM) setVariableLocked(name, value string) {
	if v.variables == nil {
		v.variables = make(map[string]string)
	}
	v.variables[name] = value
	v.publishVariablesLocked()
}

// publishVariablesLocked publishes a copy of the variables for Variable. Caller
// holds mu and calls it after every change of v.variables.
func (v *VM) publishVariablesLocked() {
	snap := make(map[string]string, len(v.variables))
	for k, val := range v.variables {
		snap[k] = val
	}
	v.varSnap.Store(&snap)
}

// Variable returns the current value of one session variable without taking
// the VM lock: it reads the copy published after the latest change, so a #var
// a trigger just ran is visible to the next command it sends. Safe to call
// under any session lock.
func (v *VM) Variable(name string) (string, bool) {
	snap := v.varSnap.Load()
	if snap == nil {
		return "", false
	}
	val, ok := (*snap)[name]
	return val, ok
}

func (v *VM) Variables() map[string]string {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make(map[string]string, len(v.variables))
	for k, val := range v.variables {
		out[k] = val
	}
	return out
}

func (v *VM) Triggers() []storage.TriggerRule {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]storage.TriggerRule, len(v.triggers))
	copy(out, v.triggers)
	return out
}

func (v *VM) Highlights() []storage.HighlightRule {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]storage.HighlightRule, len(v.highlights))
	copy(out, v.highlights)
	return out
}

func (v *VM) Substitutes() []storage.SubstituteRule {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]storage.SubstituteRule, len(v.substitutes))
	copy(out, v.substitutes)
	return out
}

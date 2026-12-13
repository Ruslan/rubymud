package vm

import (
	"fmt"
	"strings"

	"rubymud/go/internal/rulepattern"
	"rubymud/go/internal/storage"
)

// consolePattern reads the pattern argument of #action, #highlight, #sub and
// #gag: /re/ is a regexp, anything else a simple pattern, which must translate.
func consolePattern(arg string) (pattern, syntax string, err error) {
	pattern, syntax = rulepattern.ParseConsole(arg)
	if syntax == rulepattern.Pattern {
		if _, err := rulepattern.Compile(pattern); err != nil {
			return "", "", err
		}
	}
	return pattern, syntax, nil
}

// consolePatternText is how a stored pattern is shown back in the console.
func consolePatternText(pattern, syntax string) string {
	return rulepattern.FormatConsole(pattern, syntax)
}

// unArgument is the pattern argument of #unaction, #unhighlight and #unsub:
// the text inside {…} (or quotes) exactly, quotes and braces inside it kept;
// without a delimiter, the rest of the line.
func unArgument(rest string) string {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return ""
	}
	switch rest[0] {
	case '{', '\'', '"':
		arg, _ := splitBraceArg(rest)
		return arg
	}
	return rest
}

// unRefs are the stored rules an un-command argument names. /re/ names the
// regexp rule; bare text names a rule with exactly that text in either syntax,
// because bare text is how every rule made before simple patterns (all of them
// regexps) was typed.
func unRefs(arg string) []storage.RuleRef {
	pattern, syntax := rulepattern.ParseConsole(arg)
	if syntax == rulepattern.Regex {
		return []storage.RuleRef{{Pattern: pattern, Syntax: rulepattern.Regex}}
	}
	return []storage.RuleRef{{Pattern: pattern}}
}

// refsName reports whether refs name a rule with this pattern and syntax.
func refsName(refs []storage.RuleRef, pattern, syntax string) bool {
	if syntax == "" {
		syntax = rulepattern.Regex
	}
	for _, ref := range refs {
		if ref.Pattern == pattern && (ref.Syntax == "" || ref.Syntax == syntax) {
			return true
		}
	}
	return false
}

// unResults reports what an un-command did: a rule that was not there is an
// error the user sees, not a silent "removed".
func unResults(cmd, arg string, removed int64, depth int) []Result {
	switch {
	case removed == 0:
		return errorResults([]string{fmt.Sprintf("#%s: {%s} not found", cmd, arg)}, depth)
	case removed == 1:
		return echoResults([]string{fmt.Sprintf("#%s: {%s} removed", cmd, arg)}, depth)
	}
	return echoResults([]string{fmt.Sprintf("#%s: {%s} removed (%d rules)", cmd, arg, removed)}, depth)
}

// otherSyntaxNotice warns, visibly, that a console rule was saved next to a
// rule with the same text in the other syntax instead of replacing it: an old
// script that still writes a regexp without slashes now adds a simple pattern,
// and the user should know why it does not match.
func (v *VM) otherSyntaxNotice(cmd string, kind storage.PatternRuleKind, pid int64, pattern, syntax string, depth int) []Result {
	if v.store == nil || pid == 0 {
		return nil
	}
	clash, err := v.store.PatternUsedWithOtherSyntax(kind, pid, pattern, syntax)
	if err != nil || !clash {
		return nil
	}
	other := rulepattern.Regex
	if syntax == rulepattern.Regex {
		other = rulepattern.Pattern
	}
	var hint string
	if other == rulepattern.Regex {
		hint = fmt.Sprintf("a regexp rule {%s} already exists and is unchanged; this one is a simple pattern. To change the regexp rule, write it as {%s}",
			pattern, rulepattern.FormatConsole(pattern, rulepattern.Regex))
	} else {
		hint = fmt.Sprintf("a simple-pattern rule {%s} already exists and is unchanged; this one is a regexp",
			rulepattern.FormatConsole(pattern, rulepattern.Pattern))
	}
	return errorResults([]string{fmt.Sprintf("#%s: note: %s", cmd, hint)}, depth)
}

func formatAction(t storage.TriggerRule) string {
	s := fmt.Sprintf("#action {%s} {%s}", consolePatternText(t.Pattern, t.PatternSyntax), t.Command)
	if t.Priority != storage.DefaultTriggerPriority {
		s += fmt.Sprintf(" {%d}", t.Priority)
	}
	s += fmt.Sprintf(" {%s}", t.GroupName)
	if t.IsButton {
		s += " {button}"
	}
	return s
}

func (v *VM) cmdAction(rest string, depth int) []Result {
	if rest == "" {
		var lines []string
		for _, t := range v.triggers {
			lines = append(lines, formatAction(t))
		}
		if len(lines) == 0 {
			lines = append(lines, "#action: no actions defined")
		}
		return echoResults(lines, depth)
	}

	patternArg, afterPattern := splitBraceArg(rest)
	command, afterCommand := splitBraceArg(afterPattern)
	arg3, afterArg3 := splitBraceArg(afterCommand)
	arg4, afterArg4 := splitBraceArg(afterArg3)
	arg5, _ := splitBraceArg(afterArg4)
	priority, group, isButton := storage.ActionArgs(v.substituteVars(arg3), v.substituteVars(arg4), v.substituteVars(arg5))

	if patternArg == "" || command == "" {
		return echoResults([]string{"#action: usage: #action {pattern} {command} [priority] [group] [button]"}, depth)
	}
	pattern, syntax, err := consolePattern(patternArg)
	if err != nil {
		return errorResults([]string{fmt.Sprintf("#action: bad pattern {%s}: %v", patternArg, err)}, depth)
	}

	if group == "" {
		group = "default"
	}

	t := storage.NewTriggerRule()
	t.Pattern, t.PatternSyntax, t.Priority = pattern, syntax, priority
	t.Command, t.IsButton, t.GroupName = command, isButton, group

	if v.store != nil {
		pid := v.primaryProfileID()
		if pid == 0 {
			return echoResults([]string{"#action: save error: no primary profile found"}, depth)
		}
		if err := v.store.SaveTriggerRule(pid, t); err != nil {
			return echoResults([]string{fmt.Sprintf("#action: save error: %v", err)}, depth)
		}
		v.rulesVersion++
		v.ensureFresh()
		return append(echoResults([]string{formatAction(t)}, depth),
			v.otherSyntaxNotice("action", storage.TriggerRules, pid, pattern, syntax, depth)...)
	}
	v.triggers = append(v.triggers, t)
	storage.SortTriggersByPriority(v.triggers)
	v.rulesVersion++
	return echoResults([]string{formatAction(t)}, depth)
}

func (v *VM) cmdUnaction(rest string, depth int) []Result {
	arg := unArgument(rest)
	if arg == "" {
		return echoResults([]string{"#unaction: usage: #unaction {pattern}"}, depth)
	}
	refs := unRefs(arg)
	var removed int64
	if v.store != nil {
		if pid := v.primaryProfileID(); pid != 0 {
			n, err := v.store.DeleteTrigger(pid, refs...)
			if err != nil {
				return errorResults([]string{fmt.Sprintf("#unaction: error: %v", err)}, depth)
			}
			removed = n
			v.rulesVersion++
			v.ensureFresh()
		}
	} else {
		kept := v.triggers[:0]
		for _, t := range v.triggers {
			if refsName(refs, t.Pattern, t.PatternSyntax) {
				removed++
				continue
			}
			kept = append(kept, t)
		}
		v.triggers = kept
		v.rulesVersion++
	}
	return unResults("unaction", arg, removed, depth)
}

func (v *VM) cmdHighlight(rest string, depth int) []Result {
	if rest == "" {
		var lines []string
		for _, h := range v.highlights {
			lines = append(lines, formatHighlight(h))
		}
		if len(lines) == 0 {
			lines = append(lines, "#highlight: no highlights defined")
		}
		return echoResults(lines, depth)
	}

	// The pattern keeps its $vars (a template); the color and group do not.
	colorSpec, afterColor := splitBraceArg(rest)
	colorSpec = v.substituteVars(colorSpec)
	patternArg, afterPattern := splitBraceArg(strings.TrimSpace(afterColor))
	group, _ := splitBraceArg(strings.TrimSpace(afterPattern))
	group = v.substituteVars(group)

	if patternArg == "" {
		return echoResults([]string{"#highlight: usage: #highlight {color} {pattern} [group]"}, depth)
	}
	pattern, syntax, err := consolePattern(patternArg)
	if err != nil {
		return errorResults([]string{fmt.Sprintf("#highlight: bad pattern {%s}: %v", patternArg, err)}, depth)
	}
	if group == "" {
		group = "default"
	}

	h := parseColorSpec(colorSpec)
	h.Pattern = pattern
	h.PatternSyntax = syntax
	h.GroupName = group
	h.Enabled = true

	if v.store != nil {
		pid := v.primaryProfileID()
		if pid == 0 {
			return echoResults([]string{"#highlight: save error: no primary profile found"}, depth)
		}
		if err := v.store.SaveHighlight(pid, h); err != nil {
			return echoResults([]string{fmt.Sprintf("#highlight: save error: %v", err)}, depth)
		}
		v.rulesVersion++
		v.ensureFresh()
		return append(echoResults([]string{formatHighlight(h)}, depth),
			v.otherSyntaxNotice("highlight", storage.HighlightRules, pid, pattern, syntax, depth)...)
	}
	v.highlights = append(v.highlights, h)
	v.rulesVersion++
	return echoResults([]string{formatHighlight(h)}, depth)
}

func (v *VM) cmdUnhighlight(rest string, depth int) []Result {
	arg := unArgument(rest)
	if arg == "" {
		return echoResults([]string{"#unhighlight: usage: #unhighlight {pattern}"}, depth)
	}
	refs := unRefs(arg)
	var removed int64
	if v.store != nil {
		if pid := v.primaryProfileID(); pid != 0 {
			n, err := v.store.DeleteHighlight(pid, refs...)
			if err != nil {
				return errorResults([]string{fmt.Sprintf("#unhighlight: error: %v", err)}, depth)
			}
			removed = n
			v.rulesVersion++
			v.ensureFresh()
		}
	} else {
		kept := v.highlights[:0]
		for _, h := range v.highlights {
			if refsName(refs, h.Pattern, h.PatternSyntax) {
				removed++
				continue
			}
			kept = append(kept, h)
		}
		v.highlights = kept
		v.rulesVersion++
	}
	return unResults("unhighlight", arg, removed, depth)
}

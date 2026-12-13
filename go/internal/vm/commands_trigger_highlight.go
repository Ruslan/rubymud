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
	text, _ := rulepattern.FormatConsole(pattern, syntax)
	return text
}

// unPatterns are the stored patterns an un-command argument names: the text as
// typed, which is how every rule made before pattern syntaxes is stored, and
// for /re/ also the regexp inside.
func unPatterns(arg string) []string {
	patterns := []string{arg}
	if re, ok := rulepattern.ParseSlashRegex(arg); ok && re != arg {
		patterns = append(patterns, re)
	}
	return patterns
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
	} else {
		v.triggers = append(v.triggers, t)
		storage.SortTriggersByPriority(v.triggers)
		v.rulesVersion++
	}

	return echoResults([]string{formatAction(t)}, depth)
}

func (v *VM) cmdUnaction(rest string, depth int) []Result {
	pattern := strings.TrimSpace(strings.Trim(rest, "{}'\""))
	if pattern == "" {
		return echoResults([]string{"#unaction: usage: #unaction {pattern}"}, depth)
	}
	if v.store != nil {
		pid := v.primaryProfileID()
		if pid != 0 {
			if err := v.store.DeleteTrigger(pid, unPatterns(pattern)...); err != nil {
				return echoResults([]string{fmt.Sprintf("#unaction: error: %v", err)}, depth)
			}
			v.rulesVersion++
			v.ensureFresh()
		}
	}
	return echoResults([]string{fmt.Sprintf("#unaction: %s removed", pattern)}, depth)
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
	} else {
		v.highlights = append(v.highlights, h)
		v.rulesVersion++
	}

	return echoResults([]string{formatHighlight(h)}, depth)
}

func (v *VM) cmdUnhighlight(rest string, depth int) []Result {
	pattern := strings.TrimSpace(strings.Trim(rest, "{}'\""))
	if pattern == "" {
		return echoResults([]string{"#unhighlight: usage: #unhighlight {pattern}"}, depth)
	}
	if v.store != nil {
		pid := v.primaryProfileID()
		if pid != 0 {
			if err := v.store.DeleteHighlight(pid, unPatterns(pattern)...); err != nil {
				return echoResults([]string{fmt.Sprintf("#unhighlight: error: %v", err)}, depth)
			}
			v.rulesVersion++
			v.ensureFresh()
		}
	}
	return echoResults([]string{fmt.Sprintf("#unhighlight: %s removed", pattern)}, depth)
}

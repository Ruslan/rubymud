package vm

import (
	"fmt"

	"rubymud/go/internal/storage"
)

func (v *VM) cmdSubstitute(rest string, depth int) []Result {
	if rest == "" {
		var lines []string
		for _, rule := range v.substitutes {
			if rule.IsGag {
				continue
			}
			lines = append(lines, fmt.Sprintf("#sub {%s} {%s} {%s}", consolePatternText(rule.Pattern, rule.PatternSyntax), rule.Replacement, rule.GroupName))
		}
		if len(lines) == 0 {
			lines = append(lines, "#sub: no substitutions defined")
		}
		return echoResults(lines, depth)
	}

	patternArg, afterPattern := splitBraceArg(rest)
	replacement, afterReplacement := splitBraceArg(afterPattern)
	group, _ := splitBraceArg(afterReplacement)
	group = v.substituteVars(group)
	if group == "" {
		group = "default"
	}
	if patternArg == "" {
		return echoResults([]string{"#sub: usage: #sub {pattern} {replacement} [group]"}, depth)
	}
	pattern, syntax, err := consolePattern(patternArg)
	if err != nil {
		return errorResults([]string{fmt.Sprintf("#sub: bad pattern {%s}: %v", patternArg, err)}, depth)
	}

	var notice []Result
	rule := storage.NewSubstituteRule()
	rule.Pattern, rule.PatternSyntax, rule.Replacement, rule.GroupName = pattern, syntax, replacement, group
	if v.store != nil {
		pid := v.primaryProfileID()
		if pid == 0 {
			return echoResults([]string{"#sub: save error: no primary profile found"}, depth)
		}
		if err := v.store.SaveSubstituteRule(pid, rule); err != nil {
			return echoResults([]string{fmt.Sprintf("#sub: save error: %v", err)}, depth)
		}
		v.rulesVersion++
		v.ensureFresh()
		notice = v.otherSyntaxNotice("sub", storage.SubstituteRules, pid, pattern, syntax, depth)
	} else {
		v.substitutes = append(v.substitutes, rule)
		v.rulesVersion++
	}

	msg := fmt.Sprintf("#sub {%s} {%s}", patternArg, replacement)
	if group != "default" {
		msg = fmt.Sprintf("#sub {%s} {%s} {%s}", patternArg, replacement, group)
	}
	return append(echoResults([]string{msg}, depth), notice...)
}

func (v *VM) cmdGag(rest string, depth int) []Result {
	patternArg, afterPattern := splitBraceArg(rest)
	group, _ := splitBraceArg(afterPattern)
	group = v.substituteVars(group)
	if group == "" {
		group = "default"
	}
	if patternArg == "" {
		return echoResults([]string{"#gag: usage: #gag {pattern} [group]"}, depth)
	}
	pattern, syntax, err := consolePattern(patternArg)
	if err != nil {
		return errorResults([]string{fmt.Sprintf("#gag: bad pattern {%s}: %v", patternArg, err)}, depth)
	}

	var notice []Result
	rule := storage.NewSubstituteRule()
	rule.Pattern, rule.PatternSyntax, rule.IsGag, rule.GroupName = pattern, syntax, true, group
	if v.store != nil {
		pid := v.primaryProfileID()
		if pid == 0 {
			return echoResults([]string{"#gag: save error: no primary profile found"}, depth)
		}
		if err := v.store.SaveSubstituteRule(pid, rule); err != nil {
			return echoResults([]string{fmt.Sprintf("#gag: save error: %v", err)}, depth)
		}
		v.rulesVersion++
		v.ensureFresh()
		notice = v.otherSyntaxNotice("gag", storage.SubstituteRules, pid, pattern, syntax, depth)
	} else {
		v.substitutes = append(v.substitutes, rule)
		v.rulesVersion++
	}

	msg := fmt.Sprintf("#gag {%s}", patternArg)
	if group != "default" {
		msg = fmt.Sprintf("#gag {%s} {%s}", patternArg, group)
	}
	return append(echoResults([]string{msg}, depth), notice...)
}

func (v *VM) cmdUnsub(rest string, depth int) []Result {
	arg := unArgument(rest)
	if arg == "" {
		return echoResults([]string{"#unsub: usage: #unsub {pattern}"}, depth)
	}
	refs := unRefs(arg)
	var removed int64
	if v.store != nil {
		if pid := v.primaryProfileID(); pid != 0 {
			n, err := v.store.DeleteSubstitute(pid, refs...)
			if err != nil {
				return errorResults([]string{fmt.Sprintf("#unsub: error: %v", err)}, depth)
			}
			removed = n
			v.rulesVersion++
			v.ensureFresh()
		}
	} else {
		kept := v.substitutes[:0]
		for _, rule := range v.substitutes {
			if refsName(refs, rule.Pattern, rule.PatternSyntax) {
				removed++
				continue
			}
			kept = append(kept, rule)
		}
		v.substitutes = kept
		v.rulesVersion++
	}
	return unResults("unsub", arg, removed, depth)
}

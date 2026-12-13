package vm

import (
	"log"
	"regexp"

	"rubymud/go/internal/rulepattern"
)

type MatcherKind string

const (
	MatcherRegex MatcherKind = "regex"
	MatcherMud   MatcherKind = "mud"
)

type CompiledMatcher struct {
	Kind MatcherKind
	// Template is the rule's pattern as stored: a regexp template, or a simple
	// pattern when Kind is MatcherMud.
	Template string
	// EffectivePattern is the regexp actually compiled: the simple pattern
	// translated, then $vars expanded.
	EffectivePattern string
	Regex            *regexp.Regexp
	// Groups[i] is the %N that capture group i+1 binds (simple patterns with
	// out-of-order captures or %0); nil when group N is simply %N.
	Groups []int
}

func (v *VM) substitutePatternVars(template string) string {
	return v.varPattern.ReplaceAllStringFunc(template, func(match string) string {
		name := match[1:]
		if value, ok := v.variables[name]; ok {
			return regexp.QuoteMeta(value)
		}
		return "" // Undefined $var in pattern templates should expand to empty string
	})
}

// compileMatcherTemplate builds the matcher of one rule. A simple pattern is
// translated to a regexp template first; either way the template's $vars are
// expanded as quoted literals and the result compiled once per distinct regexp.
func (v *VM) compileMatcherTemplate(template, syntax string, cache map[string]*regexp.Regexp) CompiledMatcher {
	kind := MatcherRegex
	regexTemplate := template
	var groups []int
	if syntax == rulepattern.Pattern {
		kind = MatcherMud
		compiled, err := rulepattern.Compile(template)
		if err != nil {
			log.Printf("pattern compile error template=%q: %v", template, err)
			return CompiledMatcher{Kind: kind, Template: template}
		}
		regexTemplate, groups = compiled.Regex, compiled.Groups
	}
	effectivePattern := v.substitutePatternVars(regexTemplate)

	var re *regexp.Regexp
	var err error
	if cached, ok := cache[effectivePattern]; ok {
		re = cached
	} else {
		re, err = regexp.Compile(effectivePattern)
		if err != nil {
			log.Printf("pattern compile error template=%q effective=%q: %v", template, effectivePattern, err)
		}
		cache[effectivePattern] = re
	}

	return CompiledMatcher{
		Kind:             kind,
		Template:         template,
		EffectivePattern: effectivePattern,
		Regex:            re,
		Groups:           groups,
	}
}

// captures turns regexp submatches into the %0, %1, ... a rule's command or
// replacement sees.
func (m CompiledMatcher) captures(sub []string) []string {
	if m.Groups == nil || sub == nil {
		return sub
	}
	out := make([]string, maxGroup(m.Groups)+1)
	out[0] = sub[0]
	for i, n := range m.Groups {
		if i+1 < len(sub) {
			out[n] = sub[i+1]
		}
	}
	return out
}

// captureIndices is captures for submatch index pairs.
func (m CompiledMatcher) captureIndices(loc []int) []int {
	if m.Groups == nil || loc == nil {
		return loc
	}
	out := make([]int, 2*(maxGroup(m.Groups)+1))
	for i := range out {
		out[i] = -1
	}
	out[0], out[1] = loc[0], loc[1]
	for i, n := range m.Groups {
		if 2*(i+1)+1 < len(loc) {
			out[2*n], out[2*n+1] = loc[2*(i+1)], loc[2*(i+1)+1]
		}
	}
	return out
}

func maxGroup(groups []int) int {
	highest := 0
	for _, n := range groups {
		if n > highest {
			highest = n
		}
	}
	return highest
}

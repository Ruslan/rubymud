package vm

import (
	"rubymud/go/internal/rulepattern"
	"rubymud/go/internal/storage"
)

// SubstitutionPreview is what one substitution or gag does to a sample line.
type SubstitutionPreview struct {
	Matched bool
	Gagged  bool
	Result  string
}

// PreviewSubstitution runs one substitution or gag over a sample line through
// the same matcher and replacement code as live rules, with the given session
// variables. Settings shows it instead of guessing with the browser's RegExp.
func PreviewSubstitution(rule storage.SubstituteRule, variables map[string]string, sample string) SubstitutionPreview {
	v := New(nil, 0)
	for k, val := range variables {
		v.variables[k] = val
	}
	if rule.PatternSyntax == "" {
		rule.PatternSyntax = rulepattern.Regex
	}
	rule.Enabled = true
	v.substitutes = []storage.SubstituteRule{rule}
	v.rulesVersion++
	if rule.IsGag {
		if _, gagged := v.CheckGag(sample); gagged {
			return SubstitutionPreview{Matched: true, Gagged: true}
		}
		return SubstitutionPreview{Result: sample}
	}
	_, plain, overlays := v.ApplySubsAndCollectOverlays(sample, sample)
	return SubstitutionPreview{Matched: len(overlays) > 0, Result: plain}
}

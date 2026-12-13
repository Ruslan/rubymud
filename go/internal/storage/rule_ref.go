package storage

import "gorm.io/gorm"

// RuleRef names pattern rules by their stored pattern text and syntax, as the
// console un-commands do. An empty Syntax matches the text in either syntax.
type RuleRef struct {
	Pattern string
	Syntax  string
}

func deleteRules(db *gorm.DB, model any, profileID int64, refs []RuleRef) (int64, error) {
	if len(refs) == 0 {
		return 0, nil
	}
	cond := db.Where("1 = 0")
	for _, ref := range refs {
		if ref.Syntax == "" {
			cond = cond.Or("pattern = ?", ref.Pattern)
		} else {
			cond = cond.Or("pattern = ? AND pattern_syntax = ?", ref.Pattern, ref.Syntax)
		}
	}
	result := db.Where("profile_id = ?", profileID).Where(cond).Delete(model)
	return result.RowsAffected, result.Error
}

// PatternRuleKind is a table of pattern rules, for PatternUsedWithOtherSyntax.
type PatternRuleKind int

const (
	TriggerRules PatternRuleKind = iota
	HighlightRules
	SubstituteRules
)

// PatternUsedWithOtherSyntax reports whether the profile already has a rule of
// kind with this pattern text in a different syntax: typically a regexp saved
// before simple patterns existed, which an old console command re-run now
// meets as a simple pattern.
func (s *Store) PatternUsedWithOtherSyntax(kind PatternRuleKind, profileID int64, pattern, syntax string) (bool, error) {
	var model any
	switch kind {
	case TriggerRules:
		model = &TriggerRule{}
	case HighlightRules:
		model = &HighlightRule{}
	default:
		model = &SubstituteRule{}
	}
	var n int64
	err := s.db.Model(model).
		Where("profile_id = ? AND pattern = ? AND pattern_syntax <> ?", profileID, pattern, syntax).
		Count(&n).Error
	return n > 0, err
}

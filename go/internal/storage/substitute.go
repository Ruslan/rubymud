package storage

import (
	"errors"

	"gorm.io/gorm"
	"rubymud/go/internal/rulepattern"
)

type SubstituteRule struct {
	ID            int64      `gorm:"primaryKey" json:"id"`
	ProfileID     int64      `json:"profile_id"`
	Position      int        `json:"position"`
	Pattern       string     `json:"pattern"`
	PatternSyntax string     `json:"pattern_syntax"`
	Replacement   string     `json:"replacement"`
	IsGag         bool       `json:"is_gag"`
	Enabled       bool       `json:"enabled"`
	GroupName     string     `json:"group_name"`
	UpdatedAt     SQLiteTime `json:"updated_at"`
}

func (s *SubstituteRule) TableName() string {
	return "substitute_rules"
}

// BeforeSave makes a row from a caller that predates pattern syntaxes a regexp.
func (r *SubstituteRule) BeforeSave(*gorm.DB) error {
	if r.PatternSyntax == "" {
		r.PatternSyntax = rulepattern.Regex
	}
	return nil
}

// NewSubstituteRule is a substitution with the defaults a client that sends
// only some fields gets: regex syntax, enabled, group default.
func NewSubstituteRule() SubstituteRule {
	return SubstituteRule{PatternSyntax: rulepattern.Regex, Enabled: true, GroupName: "default"}
}

func (s *Store) ListSubstitutes(profileID int64) ([]SubstituteRule, error) {
	var rules []SubstituteRule
	err := s.db.Where("profile_id = ?", profileID).Order("position ASC, id ASC").Find(&rules).Error
	return rules, err
}

func (s *Store) GetSubstitute(id int64) (*SubstituteRule, error) {
	var rule SubstituteRule
	err := s.db.First(&rule, id).Error
	return &rule, err
}

func (s *Store) CreateSubstitute(rule SubstituteRule) error {
	if rule.GroupName == "" {
		rule.GroupName = "default"
	}
	if rule.IsGag {
		rule.Replacement = ""
	}
	if err := normalizePatternSyntax(&rule.PatternSyntax); err != nil {
		return err
	}
	rule.UpdatedAt = nowSQLiteTime()
	if rule.Position == 0 {
		var maxPos int
		s.db.Model(&SubstituteRule{}).Where("profile_id = ?", rule.ProfileID).Select("COALESCE(MAX(position), 0)").Scan(&maxPos)
		rule.Position = maxPos + 1
	}
	return s.db.Create(&rule).Error
}

// UpdateSubstitute stores every field of rule. An empty PatternSyntax keeps
// the stored one.
func (s *Store) UpdateSubstitute(rule SubstituteRule) error {
	if rule.GroupName == "" {
		rule.GroupName = "default"
	}
	if rule.IsGag {
		rule.Replacement = ""
	}
	rule.UpdatedAt = nowSQLiteTime()
	updates := map[string]interface{}{
		"position":    rule.Position,
		"pattern":     rule.Pattern,
		"replacement": rule.Replacement,
		"is_gag":      rule.IsGag,
		"enabled":     rule.Enabled,
		"group_name":  rule.GroupName,
		"updated_at":  rule.UpdatedAt,
	}
	if rule.PatternSyntax != "" {
		if err := normalizePatternSyntax(&rule.PatternSyntax); err != nil {
			return err
		}
		updates["pattern_syntax"] = rule.PatternSyntax
	}
	result := s.db.Model(&SubstituteRule{}).
		Where("id = ? AND profile_id = ?", rule.ID, rule.ProfileID).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("substitute rule not found")
	}
	return nil
}

func (s *Store) DeleteSubstituteByID(id, profileID int64) error {
	result := s.db.Where("id = ? AND profile_id = ?", id, profileID).Delete(&SubstituteRule{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("substitute rule not found")
	}
	return nil
}

func (s *Store) LoadSubstitutesForProfiles(profileIDs []int64) ([]SubstituteRule, error) {
	var rules []SubstituteRule
	if len(profileIDs) == 0 {
		return rules, nil
	}
	err := s.db.Where("profile_id IN ? AND enabled = ?", profileIDs, true).Order("position ASC, id ASC").Find(&rules).Error
	return rules, err
}

// SaveSubstitute creates or replaces (by pattern text) a regex substitution or
// gag.
func (s *Store) SaveSubstitute(profileID int64, pattern, replacement string, isGag bool, group string) error {
	rule := NewSubstituteRule()
	rule.Pattern, rule.Replacement, rule.IsGag, rule.GroupName = pattern, replacement, isGag, group
	return s.SaveSubstituteRule(profileID, rule)
}

// SaveSubstituteRule creates or replaces a substitution or gag made by the
// console #sub and #gag commands. Like SaveHighlight it keys on the pattern
// text and its syntax, so an existing rule never changes syntax. An empty
// PatternSyntax means regex.
func (s *Store) SaveSubstituteRule(profileID int64, rule SubstituteRule) error {
	if rule.GroupName == "" {
		rule.GroupName = "default"
	}
	if err := normalizePatternSyntax(&rule.PatternSyntax); err != nil {
		return err
	}
	var existing SubstituteRule
	err := s.db.Where("profile_id = ? AND pattern = ? AND pattern_syntax = ?", profileID, rule.Pattern, rule.PatternSyntax).First(&existing).Error
	if err == nil {
		existing.Replacement = rule.Replacement
		existing.IsGag = rule.IsGag
		existing.Enabled = true
		existing.GroupName = rule.GroupName
		existing.UpdatedAt = nowSQLiteTime()
		return s.db.Save(&existing).Error
	}

	var maxPos int
	s.db.Model(&SubstituteRule{}).Where("profile_id = ?", profileID).Select("COALESCE(MAX(position), 0)").Scan(&maxPos)
	rule.ID = 0
	rule.ProfileID = profileID
	rule.Position = maxPos + 1
	rule.Enabled = true
	rule.UpdatedAt = nowSQLiteTime()
	return s.db.Create(&rule).Error
}

// DeleteSubstitute removes the profile's substitutions and gags that any of
// refs names (the console #unsub command) and reports how many it removed.
func (s *Store) DeleteSubstitute(profileID int64, refs ...RuleRef) (int64, error) {
	return deleteRules(s.db, &SubstituteRule{}, profileID, refs)
}

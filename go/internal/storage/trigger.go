package storage

import (
	"errors"
	"sort"
	"strconv"

	"gorm.io/gorm"
	"rubymud/go/internal/rulepattern"
)

// DefaultTriggerPriority is JMC's default #action priority. Lower numbers are
// checked first.
const DefaultTriggerPriority = 5

type TriggerRule struct {
	ID             int64      `gorm:"primaryKey" json:"id"`
	ProfileID      int64      `json:"profile_id"`
	Position       int        `json:"position"`
	Name           string     `json:"name"`
	Pattern        string     `json:"pattern"`
	PatternSyntax  string     `json:"pattern_syntax"`
	Priority       int        `json:"priority"`
	Command        string     `json:"command"`
	IsButton       bool       `json:"is_button"`
	Enabled        bool       `json:"enabled"`
	StopAfterMatch bool       `json:"stop_after_match"`
	GroupName      string     `json:"group_name"`
	TargetBuffer   string     `json:"target_buffer"`
	BufferAction   string     `json:"buffer_action"`
	UpdatedAt      SQLiteTime `json:"updated_at"`
}

func (s *TriggerRule) TableName() string {
	return "trigger_rules"
}

// BeforeCreate gives a row from a caller that predates pattern syntaxes and
// priorities (it leaves PatternSyntax empty) the values every such rule had:
// a regexp at the default priority. A caller that sets PatternSyntax sets the
// priority too, so its 0 is a real JMC priority.
func (t *TriggerRule) BeforeCreate(*gorm.DB) error {
	t.applyLegacyDefaults()
	return nil
}

func (t *TriggerRule) applyLegacyDefaults() {
	if t.PatternSyntax == "" {
		t.PatternSyntax = rulepattern.Regex
		if t.Priority == 0 {
			t.Priority = DefaultTriggerPriority
		}
	}
}

// NewTriggerRule is a trigger with the defaults a client that sends only some
// fields gets: regex syntax, priority 5, enabled, group default. Decode a
// request body into it rather than into a zero value.
func NewTriggerRule() TriggerRule {
	return TriggerRule{PatternSyntax: rulepattern.Regex, Priority: DefaultTriggerPriority, Enabled: true, GroupName: "default"}
}

// ListTriggers returns a profile's triggers in the order they are checked:
// by priority, then by position.
func (s *Store) ListTriggers(profileID int64) ([]TriggerRule, error) {
	var triggers []TriggerRule
	err := s.db.Where("profile_id = ?", profileID).Order("priority ASC, position ASC, id ASC").Find(&triggers).Error
	return triggers, err
}

// SortTriggersByPriority orders triggers that are already in layer and
// position order by priority, keeping that order among equal priorities.
func SortTriggersByPriority(triggers []TriggerRule) {
	sort.SliceStable(triggers, func(i, j int) bool { return triggers[i].Priority < triggers[j].Priority })
}

// normalizePatternSyntax fills in the regex default (a rule from a client that
// does not know about syntaxes is a regexp) and rejects unknown values.
func normalizePatternSyntax(syntax *string) error {
	n, err := rulepattern.Normalize(*syntax)
	if err != nil {
		return err
	}
	*syntax = n
	return nil
}

// ValidateRulePattern reports a pattern that can never match: an empty one, or
// a simple pattern that does not translate. Regexps are compiled by the VM, as
// before, with their $vars expanded.
func ValidateRulePattern(pattern, syntax string) error {
	if pattern == "" {
		return errors.New("pattern is required")
	}
	if syntax == rulepattern.Pattern {
		_, err := rulepattern.Compile(pattern)
		return err
	}
	return nil
}

func (s *Store) GetTrigger(id int64) (*TriggerRule, error) {
	var t TriggerRule
	err := s.db.First(&t, id).Error
	return &t, err
}

func (s *Store) CreateTrigger(t TriggerRule) error {
	if t.GroupName == "" {
		t.GroupName = "default"
	}
	t.applyLegacyDefaults()
	if err := normalizePatternSyntax(&t.PatternSyntax); err != nil {
		return err
	}
	t.UpdatedAt = nowSQLiteTime()
	if t.Position == 0 {
		var maxPos int
		s.db.Model(&TriggerRule{}).Where("profile_id = ?", t.ProfileID).Select("COALESCE(MAX(position), 0)").Scan(&maxPos)
		t.Position = maxPos + 1
	}
	return s.db.Create(&t).Error
}

// UpdateTrigger stores every field of t. An empty PatternSyntax keeps the
// stored one, so a caller that does not set it never changes a rule's syntax.
func (s *Store) UpdateTrigger(t TriggerRule) error {
	if t.GroupName == "" {
		t.GroupName = "default"
	}
	t.UpdatedAt = nowSQLiteTime()
	updates := map[string]interface{}{
		"position":         t.Position,
		"name":             t.Name,
		"pattern":          t.Pattern,
		"priority":         t.Priority,
		"command":          t.Command,
		"enabled":          t.Enabled,
		"is_button":        t.IsButton,
		"stop_after_match": t.StopAfterMatch,
		"group_name":       t.GroupName,
		"target_buffer":    t.TargetBuffer,
		"buffer_action":    t.BufferAction,
		"updated_at":       t.UpdatedAt,
	}
	if t.PatternSyntax != "" {
		if err := normalizePatternSyntax(&t.PatternSyntax); err != nil {
			return err
		}
		updates["pattern_syntax"] = t.PatternSyntax
	}
	result := s.db.Model(&TriggerRule{}).
		Where("id = ? AND profile_id = ?", t.ID, t.ProfileID).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("trigger not found")
	}
	return nil
}

func (s *Store) DeleteTriggerByID(id, profileID int64) error {
	result := s.db.Where("id = ? AND profile_id = ?", id, profileID).Delete(&TriggerRule{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("trigger not found")
	}
	return nil
}

// LoadTriggersForProfiles returns the enabled triggers of the profiles in
// position order. The caller merges them by layer and then applies
// SortTriggersByPriority.
func (s *Store) LoadTriggersForProfiles(profileIDs []int64) ([]TriggerRule, error) {
	var triggers []TriggerRule
	if len(profileIDs) == 0 {
		return triggers, nil
	}
	err := s.db.Where("profile_id IN ? AND enabled = ?", profileIDs, true).Order("position ASC").Find(&triggers).Error
	return triggers, err
}

// ActionArgs reads the arguments after #action {pattern} {command}: JMC's
// {priority} {group} {button} when the first is a number, otherwise this
// client's older {group} {button}. A missing group is "".
func ActionArgs(args ...string) (priority int, group string, button bool) {
	priority = DefaultTriggerPriority
	i := 0
	if len(args) > 0 && isPriorityArg(args[0]) {
		priority, _ = strconv.Atoi(args[0])
		i = 1
	}
	if i < len(args) {
		rest := args[i+1:]
		lastGiven := true
		for _, a := range rest {
			if a != "" {
				lastGiven = false
			}
		}
		// {priority} {button}: the button flag, not a group named button.
		if i == 1 && args[i] == "button" && lastGiven {
			button = true
		} else {
			group = args[i]
		}
		for _, a := range rest {
			if a == "button" {
				button = true
			}
		}
	}
	return priority, group, button
}

func isPriorityArg(s string) bool {
	if s == "" || len(s) > 4 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// SaveTrigger appends a regex trigger with the default priority.
func (s *Store) SaveTrigger(profileID int64, pattern, command string, isButton bool, group string) error {
	t := NewTriggerRule()
	t.Pattern, t.Command, t.IsButton, t.GroupName = pattern, command, isButton, group
	return s.SaveTriggerRule(profileID, t)
}

// SaveTriggerRule appends a trigger made by the console #action command.
func (s *Store) SaveTriggerRule(profileID int64, t TriggerRule) error {
	if t.GroupName == "" {
		t.GroupName = "default"
	}
	t.applyLegacyDefaults()
	if err := normalizePatternSyntax(&t.PatternSyntax); err != nil {
		return err
	}
	var maxPos int
	s.db.Model(&TriggerRule{}).Where("profile_id = ?", profileID).Select("COALESCE(MAX(position), 0)").Scan(&maxPos)

	t.ID = 0
	t.ProfileID = profileID
	t.Position = maxPos + 1
	if t.Name == "" {
		t.Name = t.Pattern
	}
	t.Enabled = true
	t.UpdatedAt = nowSQLiteTime()
	return s.db.Create(&t).Error
}

// DeleteTrigger removes the profile's triggers whose stored pattern is any of
// patterns (the console #unaction command).
func (s *Store) DeleteTrigger(profileID int64, patterns ...string) error {
	return s.db.Where("profile_id = ? AND pattern IN ?", profileID, patterns).Delete(&TriggerRule{}).Error
}

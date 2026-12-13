package storage

import "gorm.io/gorm"

type UnifiedGroupSummary struct {
	GroupName     string `json:"group_name"`
	TotalCount    int64  `json:"total_count"`
	EnabledCount  int64  `json:"enabled_count"`
	DisabledCount int64  `json:"disabled_count"`
}

// ListUnifiedGroups aggregates rules from all domains by group name.
func (s *Store) ListUnifiedGroups(profileID int64) ([]UnifiedGroupSummary, error) {
	// We use a UNION to collect all group names and their counts from rule tables.
	query := `
		SELECT group_name, SUM(total) as total_count, SUM(enabled) as enabled_count, SUM(disabled) as disabled_count
		FROM (
			SELECT COALESCE(group_name, 'default') as group_name, COUNT(*) as total, SUM(CASE WHEN enabled THEN 1 ELSE 0 END) as enabled, SUM(CASE WHEN enabled THEN 0 ELSE 1 END) as disabled FROM alias_rules WHERE profile_id = ? GROUP BY group_name
			UNION ALL
			SELECT COALESCE(group_name, 'default') as group_name, COUNT(*) as total, SUM(CASE WHEN enabled THEN 1 ELSE 0 END) as enabled, SUM(CASE WHEN enabled THEN 0 ELSE 1 END) as disabled FROM trigger_rules WHERE profile_id = ? GROUP BY group_name
			UNION ALL
			SELECT COALESCE(group_name, 'default') as group_name, COUNT(*) as total, SUM(CASE WHEN enabled THEN 1 ELSE 0 END) as enabled, SUM(CASE WHEN enabled THEN 0 ELSE 1 END) as disabled FROM highlight_rules WHERE profile_id = ? GROUP BY group_name
			UNION ALL
			SELECT COALESCE(group_name, 'default') as group_name, COUNT(*) as total, SUM(CASE WHEN enabled THEN 1 ELSE 0 END) as enabled, SUM(CASE WHEN enabled THEN 0 ELSE 1 END) as disabled FROM substitute_rules WHERE profile_id = ? GROUP BY group_name
		) 
		GROUP BY group_name
		ORDER BY group_name ASC
	`
	var results []UnifiedGroupSummary
	err := s.db.Raw(query, profileID, profileID, profileID, profileID).Scan(&results).Error
	return results, err
}

// SetUnifiedGroupEnabled toggles a group across all rule domains at once.
func (s *Store) SetUnifiedGroupEnabled(profileID int64, group string, enabled bool) error {
	if group == "" {
		group = "default"
	}

	domains := []string{"alias_rules", "trigger_rules", "highlight_rules", "substitute_rules"}
	for _, table := range domains {
		err := s.db.Table(table).
			Where("profile_id = ? AND COALESCE(group_name, 'default') = ?", profileID, group).
			Updates(map[string]any{"enabled": enabled, "updated_at": nowSQLiteTime()}).Error
		if err != nil {
			return err
		}
	}
	return nil
}

// ListGroupsForProfiles merges ListUnifiedGroups over several profiles (a
// session's layers), in the order the names first appear.
func (s *Store) ListGroupsForProfiles(profileIDs []int64) ([]UnifiedGroupSummary, error) {
	var all []UnifiedGroupSummary
	seen := make(map[string]int)
	for _, pid := range profileIDs {
		groups, err := s.ListUnifiedGroups(pid)
		if err != nil {
			return nil, err
		}
		for _, g := range groups {
			if idx, ok := seen[g.GroupName]; ok {
				all[idx].TotalCount += g.TotalCount
				all[idx].EnabledCount += g.EnabledCount
				all[idx].DisabledCount += g.DisabledCount
				continue
			}
			seen[g.GroupName] = len(all)
			all = append(all, g)
		}
	}
	return all, nil
}

// SetGroupEnabledForProfiles switches every alias, trigger, highlight and
// substitution of group on or off in all the profiles in one transaction, and
// returns how many rules the group holds there.
func (s *Store) SetGroupEnabledForProfiles(profileIDs []int64, group string, enabled bool) (int64, error) {
	if group == "" {
		group = "default"
	}
	if len(profileIDs) == 0 {
		return 0, nil
	}
	var total int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		now := nowSQLiteTime()
		for _, table := range []string{"alias_rules", "trigger_rules", "highlight_rules", "substitute_rules"} {
			result := tx.Table(table).
				Where("profile_id IN ? AND COALESCE(group_name, 'default') = ?", profileIDs, group).
				Updates(map[string]any{"enabled": enabled, "updated_at": now})
			if result.Error != nil {
				return result.Error
			}
			total += result.RowsAffected
		}
		return nil
	})
	return total, err
}

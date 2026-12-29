package storage

// ZoneKnowledgeMark is one annotated cell of a zone as the map pane marks it:
// the short hazard and strategy texts, and only whether a note or a battle
// log exists (their text is read per cell when the popup opens).
type ZoneKnowledgeMark struct {
	X             int    `gorm:"column:x"`
	Y             int    `gorm:"column:y"`
	L             int    `gorm:"column:l"`
	Hazard        string `gorm:"column:hazard"`
	Strategy      string `gorm:"column:strategy"`
	HasNote       bool   `gorm:"column:has_note"`
	HasBattleLog  bool   `gorm:"column:has_battle_log"`
	Favorite      bool   `gorm:"column:favorite"`
	FavoriteLabel string `gorm:"column:favorite_label"`
}

// ListZoneKnowledgeMarks returns the cells of one zone of a set that carry
// knowledge or a bookmark (a bare death-trap mark is not knowledge), ordered
// by coordinate. Notes and battle logs are tested in SQL, not read.
func (s *Store) ListZoneKnowledgeMarks(mapSetID int64, zone string) ([]ZoneKnowledgeMark, error) {
	zone, err := NormalizeZoneName(zone)
	if err != nil {
		return nil, err
	}
	var rows []ZoneKnowledgeMark
	err = s.db.Raw(`SELECT x, y, l, hazard, strategy,
			note <> '' AS has_note, battle_log <> '' AS has_battle_log,
			favorite, favorite_label
		FROM room_annotations
		WHERE map_set_id = ? AND zone = ?
			AND (hazard <> '' OR strategy <> '' OR note <> '' OR battle_log <> '' OR favorite)
		ORDER BY l, x, y`, mapSetID, zone).Scan(&rows).Error
	if rows == nil {
		rows = []ZoneKnowledgeMark{}
	}
	return rows, err
}

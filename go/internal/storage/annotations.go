package storage

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RoomAnnotation is a crowdsourced/LLM overlay on ONE logical room cell of a map
// set. It is DELIBERATELY separate from the topology write-path: it is keyed by
// the logical coordinate (map_set_id, zone, x, y, l) — never by rooms.id — so it
// survives on a frozen/imported set WITHOUT forking (an annotation never touches
// edges, so no fork/undo machinery is needed). Edit-in-place by updated_at, NOT
// an append-only log.
type RoomAnnotation struct {
	ID        int64  `gorm:"primaryKey" json:"id"`
	MapSetID  int64  `gorm:"column:map_set_id" json:"map_set_id"`
	Zone      string `json:"zone"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	L         int    `json:"l"`
	DT        bool   `gorm:"column:dt" json:"dt"`
	Hazard    string `json:"hazard"`
	Note      string `json:"note"`
	BattleLog string `gorm:"column:battle_log" json:"battle_log"`
	Author    string `json:"author"`
	// DTSafeVar / DTSafeValue are the death trap's safety condition (migration
	// 040): the cell is not deadly while the session variable DTSafeVar equals
	// DTSafeValue. Both nil means no condition. The condition may sit on a cell
	// whose room is a native is_dt while DT itself is false.
	DTSafeVar   *string `gorm:"column:dt_safe_var" json:"dt_safe_var"`
	DTSafeValue *string `gorm:"column:dt_safe_value" json:"dt_safe_value"`
	// Strategy is the player's explicit instruction "what to do in this room",
	// for the player and for an agent (migration 043).
	Strategy string `gorm:"column:strategy" json:"strategy"`
	// Favorite makes the cell a bookmark of the map set; FavoriteLabel is its
	// name ('' shows the room's name) and FavoriteOrder its manual place in the
	// list (ascending, ties by name). A cell that is no bookmark keeps neither.
	Favorite      bool        `gorm:"column:favorite" json:"favorite"`
	FavoriteLabel string      `gorm:"column:favorite_label" json:"favorite_label"`
	FavoriteOrder int         `gorm:"column:favorite_order" json:"favorite_order"`
	UpdatedAt     *SQLiteTime `gorm:"column:updated_at" json:"updated_at"`
}

// HasKnowledge reports whether the row carries anything a search can find:
// a text field or a bookmark. A row with only a death-trap mark has none.
func (a RoomAnnotation) HasKnowledge() bool {
	return a.Hazard != "" || a.Note != "" || a.BattleLog != "" || a.Strategy != "" || a.Favorite
}

// DTCondition returns the annotation's safety condition, if it has one.
func (a RoomAnnotation) DTCondition() (name, value string, ok bool) {
	if a.DTSafeVar == nil || *a.DTSafeVar == "" {
		return "", "", false
	}
	if a.DTSafeValue != nil {
		value = *a.DTSafeValue
	}
	return *a.DTSafeVar, value, true
}

// ErrInvalidDTCondition is a safety condition the store refuses: an empty or
// invalid variable name, or a condition on a cell the same write unmarks.
var ErrInvalidDTCondition = errors.New("invalid death-trap safety condition")

// DTConditionPatch sets (Clear=false) or removes (Clear=true) a death trap's
// safety condition: "safe while the session variable Var equals Value".
type DTConditionPatch struct {
	Clear bool
	Var   string
	Value string
}

// ValidateDTConditionVar checks a condition's variable name: it must be a valid
// session variable name (not empty, no leading $). The name is trimmed.
func ValidateDTConditionVar(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fmt.Errorf("%w: the variable name is empty", ErrInvalidDTCondition)
	}
	if err := ValidateVariableName(trimmed); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidDTCondition, err)
	}
	return trimmed, nil
}

func (RoomAnnotation) TableName() string { return "room_annotations" }

// AnnotationFields carries the writable fields of an annotation for a partial
// update. Every field is a pointer: nil means "leave unchanged" on an existing
// row (and "use the column default" on insert). To CLEAR a field, pass an
// explicit zero value (e.g. a pointer to "" or to false) — nil never clears.
// This is the partial-update contract for UpsertRoomAnnotation / mud_room_annotate.
type AnnotationFields struct {
	DT        *bool
	Hazard    *string
	Note      *string
	BattleLog *string
	Author    *string
	Strategy  *string
	// Favorite sets (true) or removes (false) the bookmark. Removing it clears
	// FavoriteLabel and FavoriteOrder too. A non-empty FavoriteLabel or any
	// FavoriteOrder given without Favorite on a cell that is no bookmark makes
	// it one: a label is meaningless without the bookmark.
	Favorite      *bool
	FavoriteLabel *string
	FavoriteOrder *int
	// DTCond sets or clears the safety condition. Writing DT=false clears it as
	// well: removing the mark removes its condition.
	DTCond *DTConditionPatch
}

// FavoriteLabelCap bounds a bookmark name, in runes.
const FavoriteLabelCap = 200

// applyKnowledgeFields applies the strategy and bookmark fields of a partial
// update to a row (existing or new).
func applyKnowledgeFields(row *RoomAnnotation, f AnnotationFields) {
	if f.Strategy != nil {
		row.Strategy = *f.Strategy
	}
	if f.Favorite != nil {
		row.Favorite = *f.Favorite
	} else if !row.Favorite && ((f.FavoriteLabel != nil && strings.TrimSpace(*f.FavoriteLabel) != "") || f.FavoriteOrder != nil) {
		row.Favorite = true
	}
	if f.FavoriteLabel != nil {
		label := strings.TrimSpace(*f.FavoriteLabel)
		if r := []rune(label); len(r) > FavoriteLabelCap {
			label = string(r[:FavoriteLabelCap])
		}
		row.FavoriteLabel = label
	}
	if f.FavoriteOrder != nil {
		row.FavoriteOrder = *f.FavoriteOrder
	}
	if !row.Favorite {
		row.FavoriteLabel = ""
		row.FavoriteOrder = 0
	}
}

// DTConditionUsesVar reports whether a death-trap safety condition of the map
// set reads the variable name.
func (s *Store) DTConditionUsesVar(mapSetID int64, name string) (bool, error) {
	var n int64
	err := s.db.Model(&RoomAnnotation{}).Where("map_set_id = ? AND dt_safe_var = ?", mapSetID, name).Count(&n).Error
	return n > 0, err
}

// DTConditionVarsInSet returns the variable names the death-trap safety
// conditions of the map set read (nil when there are none).
func (s *Store) DTConditionVarsInSet(mapSetID int64) (map[string]struct{}, error) {
	var names []string
	if err := s.db.Model(&RoomAnnotation{}).Where("map_set_id = ? AND dt_safe_var IS NOT NULL", mapSetID).Distinct().Pluck("dt_safe_var", &names).Error; err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, nil
	}
	out := make(map[string]struct{}, len(names))
	for _, name := range names {
		out[name] = struct{}{}
	}
	return out, nil
}

// applyDTCondition applies the condition rules to a row being written;
// wasTrap says whether the cell was a death trap before this write (the row's
// mark, or a native is_dt room under it). Clearing the mark clears the
// condition, and so does a new mark that brings none on a cell that was no
// trap: a leftover condition is not inherited. Over a native trap the
// condition is the player's for that trap and a new mark keeps it.
func applyDTCondition(row *RoomAnnotation, wasTrap bool, f AnnotationFields) {
	if f.DTCond == nil && f.DT != nil && *f.DT && !wasTrap {
		row.DTSafeVar, row.DTSafeValue = nil, nil
	}
	if f.DTCond != nil {
		if f.DTCond.Clear {
			row.DTSafeVar, row.DTSafeValue = nil, nil
		} else {
			name, value := f.DTCond.Var, f.DTCond.Value
			row.DTSafeVar, row.DTSafeValue = &name, &value
		}
	}
	if f.DT != nil && !*f.DT {
		row.DTSafeVar, row.DTSafeValue = nil, nil
	}
}

// UpsertRoomAnnotation inserts-or-updates the annotation for one logical cell of
// a map set, keyed by (map_set_id, zone, x, y, l). It is edit-in-place: an
// existing row is patched with only the provided (non-nil) fields, and
// updated_at is always bumped. Fields left nil are preserved on an update and
// defaulted (empty/false) on an insert. Works regardless of the set's
// editable/frozen state — annotations never fork. Returns the resulting row.
func (s *Store) UpsertRoomAnnotation(mapSetID int64, zone string, x, y, l int, f AnnotationFields) (RoomAnnotation, error) {
	var err error
	zone, err = NormalizeZoneName(zone)
	if err != nil {
		return RoomAnnotation{}, err
	}
	if f.DTCond != nil && !f.DTCond.Clear {
		if f.DT != nil && !*f.DT {
			return RoomAnnotation{}, fmt.Errorf("%w: a safety condition needs a death-trap mark", ErrInvalidDTCondition)
		}
		name, err := ValidateDTConditionVar(f.DTCond.Var)
		if err != nil {
			return RoomAnnotation{}, err
		}
		patch := *f.DTCond
		patch.Var = name
		f.DTCond = &patch
	}
	var out RoomAnnotation
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var existing RoomAnnotation
		err := tx.Where("map_set_id = ? AND zone = ? AND x = ? AND y = ? AND l = ?",
			mapSetID, zone, x, y, l).
			// Lock the row for the read-modify-write so a concurrent upsert on the
			// same cell can't interleave and lose a partial patch.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&existing).Error
		switch err {
		case nil:
			// Edit-in-place: patch only provided fields, always bump updated_at.
			wasTrap := existing.DT
			if !wasTrap && f.DTCond == nil && f.DT != nil && *f.DT {
				var native int64
				if err := tx.Model(&Room{}).Where("map_set_id = ? AND zone = ? AND x = ? AND y = ? AND l = ? AND is_dt = ?", mapSetID, zone, x, y, l, true).Count(&native).Error; err != nil {
					return err
				}
				wasTrap = native > 0
			}
			if f.DT != nil {
				existing.DT = *f.DT
			}
			if f.Hazard != nil {
				existing.Hazard = *f.Hazard
			}
			if f.Note != nil {
				existing.Note = *f.Note
			}
			if f.BattleLog != nil {
				existing.BattleLog = *f.BattleLog
			}
			if f.Author != nil {
				existing.Author = *f.Author
			}
			applyKnowledgeFields(&existing, f)
			applyDTCondition(&existing, wasTrap, f)
			existing.UpdatedAt = nowSQLiteTimePtr()
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			out = existing
			return nil
		case gorm.ErrRecordNotFound:
			row := RoomAnnotation{
				MapSetID:  mapSetID,
				Zone:      zone,
				X:         x,
				Y:         y,
				L:         l,
				UpdatedAt: nowSQLiteTimePtr(),
			}
			if f.DT != nil {
				row.DT = *f.DT
			}
			if f.Hazard != nil {
				row.Hazard = *f.Hazard
			}
			if f.Note != nil {
				row.Note = *f.Note
			}
			if f.BattleLog != nil {
				row.BattleLog = *f.BattleLog
			}
			if f.Author != nil {
				row.Author = *f.Author
			}
			applyKnowledgeFields(&row, f)
			applyDTCondition(&row, false, f)
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			out = row
			return nil
		default:
			return err
		}
	})
	return out, err
}

// GetRoomAnnotation returns the annotation for one cell, or (row, false, nil)
// when absent. A missing annotation is not an error.
func (s *Store) GetRoomAnnotation(mapSetID int64, zone string, x, y, l int) (RoomAnnotation, bool, error) {
	var err error
	zone, err = NormalizeZoneName(zone)
	if err != nil {
		return RoomAnnotation{}, false, err
	}
	var row RoomAnnotation
	err = s.db.Where("map_set_id = ? AND zone = ? AND x = ? AND y = ? AND l = ?",
		mapSetID, zone, x, y, l).First(&row).Error
	if err == gorm.ErrRecordNotFound {
		return RoomAnnotation{}, false, nil
	}
	if err != nil {
		return RoomAnnotation{}, false, err
	}
	return row, true, nil
}

// ListRoomAnnotations returns the annotations of a set, optionally filtered to
// one zone (pass "" for all zones), ordered by coordinate for stable output.
func (s *Store) ListRoomAnnotations(mapSetID int64, zone string) ([]RoomAnnotation, error) {
	var err error
	if zone != "" {
		zone, err = NormalizeZoneName(zone)
		if err != nil {
			return nil, err
		}
	}
	q := s.db.Where("map_set_id = ?", mapSetID)
	if zone != "" {
		q = q.Where("zone = ?", zone)
	}
	var rows []RoomAnnotation
	err = q.Order("zone ASC, l ASC, x ASC, y ASC").Find(&rows).Error
	if rows == nil {
		rows = []RoomAnnotation{}
	}
	return rows, err
}

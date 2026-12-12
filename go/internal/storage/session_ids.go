package storage

import (
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// sessionIDHighWaterKey records the largest session id ever given out.
// sessions.id has no AUTOINCREMENT, so SQLite would hand a deleted session's
// id (max(id)+1) to the next one; the log archives still carry the deleted
// session's lines under that id, and the new session would show them in its
// search, exports and MCP reads. Every new session gets an id above the mark.
const sessionIDHighWaterKey = "sessions.max_id"

const sessionIDHighWaterSQL = `SELECT max(coalesce((SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = ?), 0), coalesce((SELECT max(id) FROM sessions), 0))`

// BeforeCreate gives a new session an id above every id used so far. It runs
// inside GORM's create transaction, which takes the write lock first, so two
// creates never pick the same id. Stores without app_settings (some test
// fixtures) keep SQLite's numbering.
func (r *SessionRecord) BeforeCreate(tx *gorm.DB) error {
	if r.ID != 0 {
		return nil
	}
	var mark int64
	if err := tx.Raw(sessionIDHighWaterSQL, sessionIDHighWaterKey).Scan(&mark).Error; err != nil {
		if noAppSettings(err) {
			return nil
		}
		return err
	}
	r.ID = mark + 1
	return nil
}

// AfterCreate raises the mark to the new id.
func (r *SessionRecord) AfterCreate(tx *gorm.DB) error {
	return raiseSessionIDHighWater(tx, r.ID)
}

func raiseSessionIDHighWater(tx *gorm.DB, id int64) error {
	err := tx.Exec(`INSERT INTO app_settings(key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value
WHERE CAST(app_settings.value AS INTEGER) < CAST(excluded.value AS INTEGER)`, sessionIDHighWaterKey, strconv.FormatInt(id, 10)).Error
	if noAppSettings(err) {
		return nil
	}
	return err
}

// seedSessionIDHighWater records the current largest id when there is no
// mark yet (a database from before it existed), so deleting that session
// before the next create does not free its id.
func (s *Store) seedSessionIDHighWater() error {
	var mark int64
	if err := s.db.Raw(sessionIDHighWaterSQL, sessionIDHighWaterKey).Scan(&mark).Error; err != nil {
		return err
	}
	if mark == 0 {
		return nil
	}
	return raiseSessionIDHighWater(s.db, mark)
}

func noAppSettings(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table: app_settings")
}

package storage

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
)

// LuaScript is one Lua script of a profile (prototype, see
// docs/dev/planned/lua-reactive.md). Mode is off, dry or live.
type LuaScript struct {
	ID        int64      `gorm:"primaryKey" json:"id"`
	ProfileID int64      `json:"profile_id"`
	Name      string     `json:"name"`
	Source    string     `json:"source"`
	Mode      string     `json:"mode"`
	CreatedAt SQLiteTime `json:"created_at"`
	UpdatedAt SQLiteTime `json:"updated_at"`
}

func (LuaScript) TableName() string { return "lua_scripts" }

const (
	LuaScriptMaxName   = 64
	LuaScriptMaxSource = 256 * 1024
)

// ErrLuaScriptNotFound is returned for a missing (profile, name).
var ErrLuaScriptNotFound = errors.New("lua script not found")

// ValidLuaScriptMode reports whether mode is off, dry or live.
func ValidLuaScriptMode(mode string) bool {
	return mode == "off" || mode == "dry" || mode == "live"
}

// ValidateLuaScriptName: 1-64 characters, no control characters, no slash.
func ValidateLuaScriptName(name string) error {
	if strings.TrimSpace(name) == "" || name != strings.TrimSpace(name) {
		return fmt.Errorf("script name must be nonempty without leading or trailing spaces")
	}
	if utf8.RuneCountInString(name) > LuaScriptMaxName {
		return fmt.Errorf("script name must be at most %d characters", LuaScriptMaxName)
	}
	for _, r := range name {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return fmt.Errorf("script name must not contain control characters or slashes")
		}
	}
	return nil
}

// ListLuaScripts returns a profile's scripts ordered by name.
func (s *Store) ListLuaScripts(profileID int64) ([]LuaScript, error) {
	var out []LuaScript
	err := s.db.Where("profile_id = ?", profileID).Order("name ASC").Find(&out).Error
	return out, err
}

// ListLuaScriptsForSession returns the scripts of all the session's active
// profiles in the order the session runs them: profiles as
// GetOrderedProfileIDs orders them (primary first), then by name.
func (s *Store) ListLuaScriptsForSession(sessionID int64) ([]LuaScript, error) {
	ids, err := s.GetOrderedProfileIDs(sessionID)
	if err != nil {
		return nil, err
	}
	var out []LuaScript
	for _, id := range ids {
		scripts, err := s.ListLuaScripts(id)
		if err != nil {
			return nil, err
		}
		out = append(out, scripts...)
	}
	return out, nil
}

// GetLuaScript returns one script or ErrLuaScriptNotFound.
func (s *Store) GetLuaScript(profileID int64, name string) (LuaScript, error) {
	var sc LuaScript
	err := s.db.Where("profile_id = ? AND name = ?", profileID, name).First(&sc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return sc, ErrLuaScriptNotFound
	}
	return sc, err
}

// PutLuaScript creates or replaces a script's source. mode "" keeps the
// existing mode, or makes a new script dry. created reports a new row.
func (s *Store) PutLuaScript(profileID int64, name, source, mode string) (sc LuaScript, created bool, err error) {
	if err := ValidateLuaScriptName(name); err != nil {
		return sc, false, err
	}
	if len(source) > LuaScriptMaxSource {
		return sc, false, fmt.Errorf("script source must be at most %d bytes", LuaScriptMaxSource)
	}
	if mode != "" && !ValidLuaScriptMode(mode) {
		return sc, false, fmt.Errorf("mode must be off, dry or live")
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		now := nowSQLiteTime()
		findErr := tx.Where("profile_id = ? AND name = ?", profileID, name).First(&sc).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if mode == "" {
				mode = "dry"
			}
			sc = LuaScript{ProfileID: profileID, Name: name, Source: source, Mode: mode, CreatedAt: now, UpdatedAt: now}
			created = true
			return tx.Create(&sc).Error
		}
		if findErr != nil {
			return findErr
		}
		sc.Source = source
		if mode != "" {
			sc.Mode = mode
		}
		sc.UpdatedAt = now
		return tx.Model(&LuaScript{}).Where("id = ?", sc.ID).
			Updates(map[string]any{"source": sc.Source, "mode": sc.Mode, "updated_at": sc.UpdatedAt}).Error
	})
	return sc, created, err
}

// SetLuaScriptMode switches a script off, dry or live.
func (s *Store) SetLuaScriptMode(profileID int64, name, mode string) error {
	if !ValidLuaScriptMode(mode) {
		return fmt.Errorf("mode must be off, dry or live")
	}
	res := s.db.Model(&LuaScript{}).Where("profile_id = ? AND name = ?", profileID, name).
		Updates(map[string]any{"mode": mode, "updated_at": nowSQLiteTime()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrLuaScriptNotFound
	}
	return nil
}

// DeleteLuaScript removes a script.
func (s *Store) DeleteLuaScript(profileID int64, name string) error {
	res := s.db.Where("profile_id = ? AND name = ?", profileID, name).Delete(&LuaScript{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrLuaScriptNotFound
	}
	return nil
}

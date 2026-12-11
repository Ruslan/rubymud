package storage

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// FirstRunSetup is what a first-run preset (the desktop app's, see
// internal/desktop/presets) creates in a fresh database: app settings,
// profiles with hotkeys, and sessions linked to those profiles by name.
type FirstRunSetup struct {
	Settings map[string]string
	Profiles []FirstRunProfile
	Sessions []FirstRunSession
}

type FirstRunProfile struct {
	Name    string
	Hotkeys []FirstRunHotkey
}

type FirstRunHotkey struct {
	Shortcut string
	Command  string
}

type FirstRunSession struct {
	Name string
	Host string
	Port int
	MCCP bool
	// InitialCommands is sent after connecting, one command per line (RMUD
	// asks for the encoding first: "u" picks UTF-8).
	InitialCommands string
	Profiles        []string // in layer order
	// MapperFormat is a sessions.mapper_format reference ("builtin:rmud");
	// empty keeps the default.
	MapperFormat string
}

// FirstRunSkipped is the marker value recorded when the database was not
// fresh, so a database that is emptied later is never bootstrapped.
const FirstRunSkipped = "skipped"

// ApplyFirstRun runs at most once per database, in one transaction. When
// markerKey is already set it does nothing. Otherwise, if the database is
// fresh — no sessions and no profiles, which is what migrations leave — it
// creates setup and records markerKey=appliedValue; if it is not fresh it
// only records markerKey=FirstRunSkipped. It reports whether setup was applied.
func (s *Store) ApplyFirstRun(markerKey, appliedValue string, setup FirstRunSetup) (bool, error) {
	if markerKey == "" || appliedValue == "" || appliedValue == FirstRunSkipped {
		return false, errors.New("first run: marker key and applied value are required")
	}
	applied := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var marker AppSetting
		err := tx.Where("key = ?", markerKey).First(&marker).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var sessions, profiles int64
		if err := tx.Model(&SessionRecord{}).Count(&sessions).Error; err != nil {
			return err
		}
		if err := tx.Model(&Profile{}).Count(&profiles).Error; err != nil {
			return err
		}
		if sessions > 0 || profiles > 0 {
			return tx.Save(&AppSetting{Key: markerKey, Value: FirstRunSkipped}).Error
		}

		profileIDs := make(map[string]int64, len(setup.Profiles))
		for _, p := range setup.Profiles {
			row := Profile{Name: p.Name, CreatedAt: nowSQLiteTime()}
			if err := tx.Create(&row).Error; err != nil {
				return fmt.Errorf("create profile %q: %w", p.Name, err)
			}
			profileIDs[p.Name] = row.ID
			for i, h := range p.Hotkeys {
				hotkey := HotkeyRule{ProfileID: row.ID, Position: i + 1, Shortcut: h.Shortcut, Command: h.Command}
				if err := tx.Create(&hotkey).Error; err != nil {
					return fmt.Errorf("create hotkey %q: %w", h.Shortcut, err)
				}
			}
		}
		for _, sess := range setup.Sessions {
			mccp := 0
			if sess.MCCP {
				mccp = 1
			}
			row := SessionRecord{
				Name: sess.Name, MudHost: sess.Host, MudPort: sess.Port, Status: "disconnected",
				InitialCommands: sess.InitialCommands,
				AnsiTheme:       "classic", Timezone: "UTC", TZFollow: 1, MCCPEnabled: mccp,
			}
			// MCCPEnabled has a gorm default of 1, so a zero would be dropped.
			if err := tx.Select("*").Omit("id").Create(&row).Error; err != nil {
				return fmt.Errorf("create session %q: %w", sess.Name, err)
			}
			if sess.MapperFormat != "" {
				if err := tx.Model(&SessionRecord{}).Where("id = ?", row.ID).Update("mapper_format", sess.MapperFormat).Error; err != nil {
					return fmt.Errorf("set room format of %q: %w", sess.Name, err)
				}
			}
			for i, name := range sess.Profiles {
				id, ok := profileIDs[name]
				if !ok {
					return fmt.Errorf("session %q names unknown profile %q", sess.Name, name)
				}
				if err := tx.Create(&SessionProfile{SessionID: row.ID, ProfileID: id, OrderIndex: i}).Error; err != nil {
					return err
				}
			}
		}
		for key, value := range setup.Settings {
			if err := tx.Save(&AppSetting{Key: key, Value: value}).Error; err != nil {
				return fmt.Errorf("save app setting %q: %w", key, err)
			}
		}
		if err := tx.Save(&AppSetting{Key: markerKey, Value: appliedValue}).Error; err != nil {
			return err
		}
		applied = true
		return nil
	})
	return applied, err
}

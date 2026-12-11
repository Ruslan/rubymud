package storage

import (
	"path/filepath"
	"testing"
)

// A first-run session with MCCP off is stored off. The column's gorm default
// (1) must not turn the zero back into "on".
func TestApplyFirstRunKeepsMCCPOff(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	applied, err := store.ApplyFirstRun("test.first_run", "custom", FirstRunSetup{
		Profiles: []FirstRunProfile{{Name: "Test Location"}},
		Sessions: []FirstRunSession{
			{Name: "Test Location", Host: "test.invalid", Port: 4000, MCCP: false, Profiles: []string{"Test Location"}},
			{Name: "Other Test Location", Host: "other.test.invalid", Port: 4001, MCCP: true},
		},
	})
	if err != nil || !applied {
		t.Fatalf("ApplyFirstRun = %v, %v", applied, err)
	}
	sessions, err := store.ListSessions()
	if err != nil || len(sessions) != 2 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	if sessions[0].MCCPEnabled != 0 || sessions[1].MCCPEnabled != 1 {
		t.Fatalf("mccp_enabled = %d, %d; want 0, 1", sessions[0].MCCPEnabled, sessions[1].MCCPEnabled)
	}
}

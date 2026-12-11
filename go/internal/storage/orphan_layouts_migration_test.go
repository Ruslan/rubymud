package storage

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// v0.3.0 deleted rooms without their room_layouts row. 035 drops exactly those
// orphans (no room at the logical key in the SAME set) and leaves every live
// room's screen position alone.
func TestMigration035DropsOnlyOrphanedScreenPositions(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	const fence = "035_drop_orphan_room_layouts.sql"
	if err := db.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, fence).Error; err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(db); err != nil {
		t.Fatalf("migrate through 034: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO map_sets (id,name) VALUES (1,'one'),(2,'two')`,
		// Set 2 has a room at (5,0,0); set 1 does not.
		`INSERT INTO rooms (map_set_id,zone,x,y,l,hint,desc,edirs,doors) VALUES (1,'Z',0,0,0,'Kept','','[]','[]'),(2,'Z',5,0,0,'Elsewhere','','[]','[]')`,
		// A live room's placement: kept.
		`INSERT INTO room_layouts (map_set_id,zone,x,y,l,display_x,display_y,display_l,pinned,updated_at) VALUES (1,'Z',0,0,0,3,3,0,1,'2026-01-01T00:00:00Z')`,
		// A deleted room's placement in set 1: an orphan even though set 2 has a
		// room at the same logical key.
		`INSERT INTO room_layouts (map_set_id,zone,x,y,l,display_x,display_y,display_l,pinned,updated_at) VALUES (1,'Z',5,0,0,4,4,0,0,'2026-01-01T00:00:00Z')`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := db.Exec(`DELETE FROM schema_migrations WHERE version=?`, fence).Error; err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(db); err != nil {
		t.Fatalf("apply 035: %v", err)
	}
	var rows []RoomLayout
	if err := db.Order("map_set_id,x").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].MapSetID != 1 || rows[0].X != 0 || rows[0].DisplayX != 3 || !rows[0].Pinned {
		t.Fatalf("layouts after 035=%#v", rows)
	}
}

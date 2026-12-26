package storage

import (
	"strings"
	"testing"
)

// Migration 042: a vnum is unique within a map set, any number of rooms have
// none, and the same vnum may appear in another map set (a fork, a second
// map of the same world).
func TestRoomVnumIsUniquePerMapSetWherePresent(t *testing.T) {
	store := newMapperTestStore(t)
	v := int64(50003)
	area := int64(5000)
	x, y, size := -12243, 84, 8
	a, err := store.CreateMapSet(MapSetInput{Name: "a", Rooms: []Room{
		{Zone: "Z", X: 0, Hint: "One", EDirs: `[]`, Doors: `[]`, Vnum: &v, KxArea: &area, KxX: &x, KxY: &y, KxXSize: &size, KxYSize: &size},
		{Zone: "Z", X: 1, Hint: "Two", EDirs: `[]`, Doors: `[]`},
		{Zone: "Z", X: 2, Hint: "Three", EDirs: `[]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMapSet(MapSetInput{Name: "b", Rooms: []Room{{Zone: "Z", Hint: "One", EDirs: `[]`, Doors: `[]`, Vnum: &v}}}); err != nil {
		t.Fatalf("the same vnum in another map set: %v", err)
	}
	dup := Room{MapSetID: a, Zone: "Z", X: 3, Hint: "Twin", EDirs: `[]`, Doors: `[]`, Vnum: &v}
	if err := store.DB().Create(&dup).Error; err == nil || !strings.Contains(strings.ToLower(err.Error()), "unique") {
		t.Fatalf("a second room with the same vnum in one set: %v", err)
	}
	got := roomAt(t, store, a, "Z", 0, 0, 0)
	if got.Vnum == nil || *got.Vnum != v || got.KxArea == nil || *got.KxArea != area || got.KxX == nil || *got.KxX != x || got.KxY == nil || *got.KxY != y || got.KxZ != nil || got.KxXSize == nil || *got.KxXSize != size || *got.KxYSize != size {
		t.Fatalf("room = %+v", got)
	}
	fork, err := store.ForkMapSet(a)
	if err != nil {
		t.Fatal(err)
	}
	if f := roomAt(t, store, fork, "Z", 0, 0, 0); f.Vnum == nil || *f.Vnum != v {
		t.Fatalf("the fork lost the vnum: %+v", f)
	}
}

// Migration 042 also removes the startup commands command history used to
// keep (kind "connect": auto-login lines, maybe a password); other history
// stays.
func TestMigration042RemovesConnectHistory(t *testing.T) {
	store := newMapperTestStore(t)
	db := store.DB()
	if err := db.Exec(`INSERT INTO history_entries (session_id, kind, line) VALUES
		(1, 'connect', 'Adventurer'), (1, 'connect', 'hunter2'), (1, 'input', 'look'), (1, 'trigger', 'wave')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`DELETE FROM schema_migrations WHERE version = '042_room_vnum_kxwt.sql'`).Error; err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(db); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	if err := db.Raw(`SELECT kind FROM history_entries ORDER BY id`).Scan(&kinds).Error; err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 2 || kinds[0] != "input" || kinds[1] != "trigger" {
		t.Fatalf("history kinds after 042 = %v, want [input trigger]", kinds)
	}
}

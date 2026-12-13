package storage

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// A death-trap mark's safety condition: set with the mark, kept by writes that
// do not touch it, cleared on request and by taking the mark off, and refused
// with an empty variable name or on a write that unmarks the cell.
func TestDTSafetyConditionUpsertRules(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(sampleInput())
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	cond := func(a RoomAnnotation) string {
		name, value, ok := a.DTCondition()
		if !ok {
			return "-"
		}
		return name + "=" + value
	}

	a, err := store.UpsertRoomAnnotation(id, "Alpha", 3, 4, 0, AnnotationFields{DT: bPtr(true), DTCond: &DTConditionPatch{Var: " fly ", Value: "1"}})
	if err != nil {
		t.Fatalf("mark with condition: %v", err)
	}
	if !a.DT || cond(a) != "fly=1" {
		t.Fatalf("mark with condition = dt %v cond %s", a.DT, cond(a))
	}
	// A note leaves the condition alone; it is read back from the database.
	if _, err := store.UpsertRoomAnnotation(id, "Alpha", 3, 4, 0, AnnotationFields{Note: ptrStr("no-fly")}); err != nil {
		t.Fatalf("note: %v", err)
	}
	got, ok, err := store.GetRoomAnnotation(id, "Alpha", 3, 4, 0)
	if err != nil || !ok || cond(got) != "fly=1" || got.Note != "no-fly" {
		t.Fatalf("after note = %+v ok %v err %v", got, ok, err)
	}
	// An empty value is a value: safe only while the variable is set to "".
	got, err = store.UpsertRoomAnnotation(id, "Alpha", 3, 4, 0, AnnotationFields{DTCond: &DTConditionPatch{Var: "fly", Value: ""}})
	if err != nil || cond(got) != "fly=" {
		t.Fatalf("empty value = %s err %v", cond(got), err)
	}
	// Taking the mark off clears the condition.
	got, err = store.UpsertRoomAnnotation(id, "Alpha", 3, 4, 0, AnnotationFields{DT: bPtr(false)})
	if err != nil || got.DT || cond(got) != "-" {
		t.Fatalf("unmark = dt %v cond %s err %v", got.DT, cond(got), err)
	}
	var nulls int64
	if err := store.db.Raw(`SELECT count(*) FROM room_annotations WHERE map_set_id=? AND x=3 AND dt_safe_var IS NULL AND dt_safe_value IS NULL`, id).Scan(&nulls).Error; err != nil || nulls != 1 {
		t.Fatalf("unmarked row keeps NULL condition columns: n=%d err=%v", nulls, err)
	}

	// A condition alone (a native is_dt room has no mark of its own), then cleared.
	got, err = store.UpsertRoomAnnotation(id, "Alpha", 5, 5, 0, AnnotationFields{DTCond: &DTConditionPatch{Var: "fly", Value: "1"}})
	if err != nil || got.DT || cond(got) != "fly=1" {
		t.Fatalf("condition without mark = dt %v cond %s err %v", got.DT, cond(got), err)
	}
	got, err = store.UpsertRoomAnnotation(id, "Alpha", 5, 5, 0, AnnotationFields{DTCond: &DTConditionPatch{Clear: true}})
	if err != nil || cond(got) != "-" {
		t.Fatalf("clear = %s err %v", cond(got), err)
	}

	// A condition left without a mark (over a native trap) is not inherited by a
	// later mark that brings none; re-marking a marked cell keeps its own.
	if _, err := store.UpsertRoomAnnotation(id, "Alpha", 6, 6, 0, AnnotationFields{DTCond: &DTConditionPatch{Var: "fly", Value: "1"}}); err != nil {
		t.Fatalf("condition without mark: %v", err)
	}
	got, err = store.UpsertRoomAnnotation(id, "Alpha", 6, 6, 0, AnnotationFields{DT: bPtr(true)})
	if err != nil || !got.DT || cond(got) != "-" {
		t.Fatalf("a new mark without a condition = dt %v cond %s err %v, want no inherited condition", got.DT, cond(got), err)
	}
	if _, err := store.UpsertRoomAnnotation(id, "Alpha", 6, 6, 0, AnnotationFields{DTCond: &DTConditionPatch{Var: "swim", Value: "да"}}); err != nil {
		t.Fatalf("condition on the mark: %v", err)
	}
	got, err = store.UpsertRoomAnnotation(id, "Alpha", 6, 6, 0, AnnotationFields{DT: bPtr(true)})
	if err != nil || cond(got) != "swim=да" {
		t.Fatalf("re-marking a marked cell = cond %s err %v, want its condition kept", cond(got), err)
	}

	// Over a native is_dt room the condition row has no mark of its own; a mark
	// set later (by an agent, say) keeps the player's condition for that trap.
	nativeSet, err := store.CreateMapSet(MapSetInput{Name: "native", ZoneCount: 1, RoomCount: 1, Rooms: []Room{
		{Zone: "Alpha", X: 7, Y: 7, L: 0, Hint: "Обрыв", Desc: "Обрыв", Exits: "", EDirs: "[]", Doors: "[]", IsDT: true},
	}})
	if err != nil {
		t.Fatalf("CreateMapSet native: %v", err)
	}
	if _, err := store.UpsertRoomAnnotation(nativeSet, "Alpha", 7, 7, 0, AnnotationFields{DTCond: &DTConditionPatch{Var: "fly", Value: "1"}}); err != nil {
		t.Fatalf("condition over the native trap: %v", err)
	}
	got, err = store.UpsertRoomAnnotation(nativeSet, "Alpha", 7, 7, 0, AnnotationFields{DT: bPtr(true)})
	if err != nil || !got.DT || cond(got) != "fly=1" {
		t.Fatalf("a mark over a native trap = dt %v cond %s err %v, want the player's condition kept", got.DT, cond(got), err)
	}

	for name, f := range map[string]AnnotationFields{
		"empty name":      {DT: bPtr(true), DTCond: &DTConditionPatch{Var: "  ", Value: "1"}},
		"dollar name":     {DT: bPtr(true), DTCond: &DTConditionPatch{Var: "$fly", Value: "1"}},
		"unmark with one": {DT: bPtr(false), DTCond: &DTConditionPatch{Var: "fly", Value: "1"}},
	} {
		if _, err := store.UpsertRoomAnnotation(id, "Alpha", 9, 9, 0, f); !errors.Is(err, ErrInvalidDTCondition) {
			t.Fatalf("%s: err = %v, want ErrInvalidDTCondition", name, err)
		}
	}
	if _, ok, _ := store.GetRoomAnnotation(id, "Alpha", 9, 9, 0); ok {
		t.Fatal("a refused condition wrote a row")
	}
}

// Migration 040 adds the condition columns to an existing table: old marks keep
// their data and get no condition.
func TestMigration040AddsEmptyDTConditionToExistingMarks(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if err := db.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO schema_migrations (version) VALUES ('040_dt_safety_condition.sql')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := MigrateForTest(db); err != nil {
		t.Fatalf("migrate to 039: %v", err)
	}
	var cols int64
	if err := db.Raw(`SELECT count(*) FROM pragma_table_info('room_annotations') WHERE name IN ('dt_safe_var','dt_safe_value')`).Scan(&cols).Error; err != nil || cols != 0 {
		t.Fatalf("before 040: %d condition columns, err %v", cols, err)
	}
	if err := db.Exec(`INSERT INTO map_sets (id, name) VALUES (1, 'old')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO room_annotations (map_set_id, zone, x, y, l, dt, note) VALUES (1, 'Alpha', -2, 0, 0, 1, 'old mark')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`DELETE FROM schema_migrations WHERE version = '040_dt_safety_condition.sql'`).Error; err != nil {
		t.Fatal(err)
	}
	if err := MigrateForTest(db); err != nil {
		t.Fatalf("migrate 040: %v", err)
	}
	if err := db.Raw(`SELECT count(*) FROM pragma_table_info('room_annotations') WHERE name IN ('dt_safe_var','dt_safe_value') AND "notnull" = 0`).Scan(&cols).Error; err != nil || cols != 2 {
		t.Fatalf("after 040: %d nullable condition columns, err %v", cols, err)
	}
	var rows []RoomAnnotation
	if err := db.Find(&rows).Error; err != nil {
		t.Fatalf("read after 040: %v", err)
	}
	if len(rows) != 1 || !rows[0].DT || rows[0].Note != "old mark" || rows[0].DTSafeVar != nil || rows[0].DTSafeValue != nil {
		t.Fatalf("after 040 = %+v", rows)
	}
}

package storage

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func iPtr(v int) *int { return &v }

// Migration 043 adds strategy and the bookmark columns to an existing table:
// old rows keep their data and get no strategy and no bookmark.
func TestMigration043AddsKnowledgeColumnsToExistingRows(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if err := db.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO schema_migrations (version) VALUES ('043_room_knowledge_bookmarks.sql')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := MigrateForTest(db); err != nil {
		t.Fatalf("migrate to 042: %v", err)
	}
	var cols int64
	if err := db.Raw(`SELECT count(*) FROM pragma_table_info('room_annotations') WHERE name IN ('strategy','favorite','favorite_label','favorite_order')`).Scan(&cols).Error; err != nil || cols != 0 {
		t.Fatalf("before 043: %d knowledge columns, err %v", cols, err)
	}
	if err := db.Exec(`INSERT INTO map_sets (id, name) VALUES (1, 'old')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO room_annotations (map_set_id, zone, x, y, l, dt, hazard, note) VALUES (1, 'Alpha', 3, 0, 0, 1, 'old hazard', 'old note')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`DELETE FROM schema_migrations WHERE version = '043_room_knowledge_bookmarks.sql'`).Error; err != nil {
		t.Fatal(err)
	}
	if err := MigrateForTest(db); err != nil {
		t.Fatalf("migrate 043: %v", err)
	}
	if err := db.Raw(`SELECT count(*) FROM pragma_table_info('room_annotations') WHERE name IN ('strategy','favorite','favorite_label','favorite_order') AND "notnull" = 1`).Scan(&cols).Error; err != nil || cols != 4 {
		t.Fatalf("after 043: %d NOT NULL knowledge columns, err %v", cols, err)
	}
	var rows []RoomAnnotation
	if err := db.Find(&rows).Error; err != nil {
		t.Fatalf("read after 043: %v", err)
	}
	if len(rows) != 1 || !rows[0].DT || rows[0].Hazard != "old hazard" || rows[0].Note != "old note" ||
		rows[0].Strategy != "" || rows[0].Favorite || rows[0].FavoriteLabel != "" || rows[0].FavoriteOrder != 0 {
		t.Fatalf("after 043 = %+v", rows)
	}
}

// Strategy and the bookmark fields follow the partial-update contract: omitted
// is unchanged, an empty string clears, and the bookmark rules hold (a label
// alone makes a bookmark, removing the bookmark clears its label and order).
func TestUpsertRoomAnnotationStrategyAndBookmarkPartialUpdate(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(sampleInput())
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	a, err := store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{Strategy: ptrStr("ждать у двери"), Note: ptrStr("тихо")})
	if err != nil || a.Strategy != "ждать у двери" || a.Favorite {
		t.Fatalf("create = %+v, %v", a, err)
	}
	a, err = store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{Hazard: ptrStr("сквозняк")})
	if err != nil || a.Strategy != "ждать у двери" || a.Note != "тихо" || a.Hazard != "сквозняк" {
		t.Fatalf("an omitted strategy changed: %+v, %v", a, err)
	}
	// A label on a cell that is no bookmark makes it one.
	a, err = store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{FavoriteLabel: ptrStr("  Северная башня  ")})
	if err != nil || !a.Favorite || a.FavoriteLabel != "Северная башня" {
		t.Fatalf("label alone = %+v, %v", a, err)
	}
	a, err = store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{FavoriteOrder: iPtr(3)})
	if err != nil || !a.Favorite || a.FavoriteLabel != "Северная башня" || a.FavoriteOrder != 3 {
		t.Fatalf("order = %+v, %v", a, err)
	}
	// An empty label on a bookmark keeps the bookmark and shows the room name.
	a, err = store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{FavoriteLabel: ptrStr("")})
	if err != nil || !a.Favorite || a.FavoriteLabel != "" || a.FavoriteOrder != 3 {
		t.Fatalf("empty label = %+v, %v", a, err)
	}
	// Removing the bookmark clears its label and order, and nothing else.
	if _, err := store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{FavoriteLabel: ptrStr("Башня")}); err != nil {
		t.Fatal(err)
	}
	a, err = store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{Favorite: bPtr(false)})
	if err != nil || a.Favorite || a.FavoriteLabel != "" || a.FavoriteOrder != 0 || a.Strategy != "ждать у двери" || a.Hazard != "сквозняк" {
		t.Fatalf("unbookmark = %+v, %v", a, err)
	}
	// An empty strategy clears it.
	a, err = store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{Strategy: ptrStr("")})
	if err != nil || a.Strategy != "" || a.Note != "тихо" {
		t.Fatalf("clear strategy = %+v, %v", a, err)
	}
	got, ok, err := store.GetRoomAnnotation(id, "Alpha", -1, 2, 0)
	if err != nil || !ok || got.Strategy != "" || got.Favorite || got.Hazard != "сквозняк" {
		t.Fatalf("stored = %+v ok=%v err=%v", got, ok, err)
	}
}

// The knowledge search folds case in Go (SQLite's lower/LIKE fold only ASCII),
// reads ё as е, spans every zone of the set, reports which field matched, and
// matches the room name and the bookmark label; a bare death-trap mark is no
// knowledge.
func TestSearchRoomKnowledgeCyrillicAcrossZones(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(sampleInput())
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	other, err := store.CreateMapSet(sampleInput())
	if err != nil {
		t.Fatalf("CreateMapSet other: %v", err)
	}
	write := func(set int64, zone string, x, y, l int, f AnnotationFields) {
		t.Helper()
		if _, err := store.UpsertRoomAnnotation(set, zone, x, y, l, f); err != nil {
			t.Fatalf("upsert %s %d,%d,%d: %v", zone, x, y, l, err)
		}
	}
	write(id, "Alpha", -1, 2, 0, AnnotationFields{Note: ptrStr("Здесь продают СВЕТЯЩИЕСЯ браслеты")})
	write(id, "Beta", 0, 0, 1, AnnotationFields{Strategy: ptrStr("купить светящийся ёж-амулет")})
	write(id, "Beta", 7, 7, 1, AnnotationFields{FavoriteLabel: ptrStr("Лавка Светлячка")}) // no room there
	write(id, "Alpha", 0, 0, 0, AnnotationFields{DT: bPtr(true)})                          // "Alpha Start": a bare mark
	write(other, "Alpha", -1, 2, 0, AnnotationFields{Note: ptrStr("светящиеся браслеты в другом наборе")})

	hits, err := store.SearchRoomKnowledge(id, "СВЕТ")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("hits = %+v, want 3 across both zones of the set, none from the other set", hits)
	}
	byZone := map[string][]KnowledgeHit{}
	for _, h := range hits {
		byZone[h.Zone] = append(byZone[h.Zone], h)
	}
	if a := byZone["Alpha"]; len(a) != 1 || a[0].Match.Field != KnowledgeFieldNote || a[0].RoomName != "Alpha North" || !a[0].RoomExists {
		t.Fatalf("Alpha hit = %+v", a)
	}
	if b := byZone["Beta"]; len(b) != 2 || b[0].Match.Field != KnowledgeFieldStrategy || b[1].Match.Field != KnowledgeFieldBookmark || b[1].RoomExists {
		t.Fatalf("Beta hits = %+v", b)
	}
	// ё/е and upper case fold; the bookmark label matches on a cell with no room.
	if hits, _ := store.SearchRoomKnowledge(id, "ЕЖ"); len(hits) != 1 || hits[0].Match.Field != KnowledgeFieldStrategy {
		t.Fatalf("ё/е fold = %+v", hits)
	}
	if hits, _ := store.SearchRoomKnowledge(id, "светлячк"); len(hits) != 1 || hits[0].Match.Field != KnowledgeFieldBookmark || hits[0].RoomExists {
		t.Fatalf("bookmark label hit = %+v", hits)
	}
	// The room name of an annotated cell matches; a bare dt mark does not.
	if hits, _ := store.SearchRoomKnowledge(id, "north"); len(hits) != 1 || hits[0].Match.Field != KnowledgeFieldRoomName {
		t.Fatalf("room name hit = %+v", hits)
	}
	if hits, _ := store.SearchRoomKnowledge(id, "start"); len(hits) != 0 {
		t.Fatalf("a bare death-trap mark matched: %+v", hits)
	}
	if hits, _ := store.SearchRoomKnowledge(id, "   "); len(hits) != 0 {
		t.Fatalf("an empty query matched: %+v", hits)
	}
}

func TestListBookmarksOrderAndSearch(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(sampleInput())
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	for _, w := range []struct {
		zone    string
		x, y, l int
		f       AnnotationFields
	}{
		{"Alpha", -1, 2, 0, AnnotationFields{Favorite: bPtr(true)}},                                        // "Alpha North"
		{"Beta", 0, 0, 1, AnnotationFields{FavoriteLabel: ptrStr("Гостиница")}},                            // label
		{"Beta", 5, 5, 1, AnnotationFields{FavoriteLabel: ptrStr("Ёлка"), FavoriteOrder: iPtr(-1)}},        // first by order
		{"Alpha", 0, 0, 0, AnnotationFields{Note: ptrStr("no bookmark here")}},                             // not listed
		{"Alpha", 9, 9, 0, AnnotationFields{FavoriteLabel: ptrStr("гостиница у моря"), Note: ptrStr("x")}}, // second inn
	} {
		if _, err := store.UpsertRoomAnnotation(id, w.zone, w.x, w.y, w.l, w.f); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.ListBookmarks(id, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range list {
		names = append(names, b.DisplayName())
	}
	want := []string{"Ёлка", "Alpha North", "Гостиница", "гостиница у моря"}
	if len(names) != len(want) {
		t.Fatalf("bookmarks = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("bookmarks = %v, want %v", names, want)
		}
	}
	if list, _ := store.ListBookmarks(id, "ГОСТИН"); len(list) != 2 {
		t.Fatalf("search = %+v, want both inns", list)
	}
	if list, _ := store.ListBookmarks(id, "елк"); len(list) != 1 || list[0].FavoriteLabel != "Ёлка" {
		t.Fatalf("ё search = %+v", list)
	}
	if list, _ := store.ListBookmarks(id, "beta"); len(list) != 2 {
		t.Fatalf("zone search = %+v", list)
	}
}

// A topology fork copies the knowledge and bookmark fields with the overlay.
func TestForkCopiesKnowledgeAndBookmarks(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(sampleInput())
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	if _, err := store.UpsertRoomAnnotation(id, "Alpha", -1, 2, 0, AnnotationFields{Strategy: ptrStr("plan"), FavoriteLabel: ptrStr("Tower"), FavoriteOrder: iPtr(2)}); err != nil {
		t.Fatal(err)
	}
	forkID, err := store.ForkMapSet(id)
	if err != nil {
		t.Fatalf("ForkMapSet: %v", err)
	}
	got, ok, err := store.GetRoomAnnotation(forkID, "Alpha", -1, 2, 0)
	if err != nil || !ok || got.Strategy != "plan" || !got.Favorite || got.FavoriteLabel != "Tower" || got.FavoriteOrder != 2 {
		t.Fatalf("fork annotation = %+v ok=%v err=%v", got, ok, err)
	}
}

// Knowledge and bookmarks are an overlay: a zone rename carries them and undo
// brings them back; deleting the room leaves them in place (the bookmark is
// listed with no room, no walk target) and undoing the delete restores the
// room under them. None of it is part of topology undo itself.
func TestKnowledgeFollowsZoneRenameAndSurvivesRoomDeleteUndo(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "k", Rooms: []Room{
		{Zone: "A", X: 0, Y: 0, L: 0, Hint: "Харчевня", EDirs: `["S"]`, Doors: "[]"},
		{Zone: "A", X: 1, Y: 0, L: 0, Hint: "Двор", EDirs: `["N"]`, Doors: "[]"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertRoomAnnotation(id, "A", 1, 0, 0, AnnotationFields{Strategy: ptrStr("кормить кота"), FavoriteLabel: ptrStr("Кошачий двор"), FavoriteOrder: iPtr(4)}); err != nil {
		t.Fatal(err)
	}
	check := func(zone string, roomExists bool) {
		t.Helper()
		list, err := store.ListBookmarks(id, "кошач")
		if err != nil || len(list) != 1 {
			t.Fatalf("bookmarks = %+v, %v", list, err)
		}
		b := list[0]
		if b.Zone != zone || b.Strategy != "кормить кота" || b.FavoriteOrder != 4 || b.RoomExists != roomExists {
			t.Fatalf("bookmark = %+v, want zone %s room_exists %v", b, zone, roomExists)
		}
	}
	check("A", true)

	p, err := store.PreviewZoneMove(id, ZoneMoveInput{SourceZone: "A", TargetZone: "Б", AllSource: true})
	if err != nil {
		t.Fatal(err)
	}
	before, _, found, err := store.ApplyZoneMove(id, ZoneMoveInput{SourceZone: "A", TargetZone: "Б", AllSource: true, ExpectedRevision: p.Revision})
	if err != nil || !found {
		t.Fatalf("rename found=%v err=%v", found, err)
	}
	check("Б", true)
	if ok, err := store.RestoreTopologyBefore(id, before); err != nil || !ok {
		t.Fatalf("undo rename ok=%v err=%v", ok, err)
	}
	check("A", true)

	before, found, err = store.ApplyTopologyOp(id, TopologyOp{Kind: TopoDeleteRoom, Zone: "A", X: 1, Y: 0, L: 0})
	if err != nil || !found {
		t.Fatalf("delete found=%v err=%v", found, err)
	}
	check("A", false)
	if ok, err := store.RestoreTopologyBefore(id, before); err != nil || !ok {
		t.Fatalf("undo delete ok=%v err=%v", ok, err)
	}
	check("A", true)
}

// The bookmark list reads the partial bookmark index of migration 043.
func TestListBookmarksUsesTheBookmarkIndex(t *testing.T) {
	store := newMapperTestStore(t)
	type planRow struct {
		Detail string `gorm:"column:detail"`
	}
	var plan []planRow
	err := store.db.Raw(`EXPLAIN QUERY PLAN SELECT a.*, r.hint AS room_name, r.id AS room_id FROM room_annotations AS a
		LEFT JOIN rooms r ON r.map_set_id = a.map_set_id AND r.zone = a.zone AND r.x = a.x AND r.y = a.y AND r.l = a.l
		WHERE a.map_set_id = ? AND a.favorite = 1`, 1).Scan(&plan).Error
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range plan {
		if strings.Contains(p.Detail, "idx_room_annotations_favorite") {
			return
		}
	}
	t.Fatalf("plan = %+v, want idx_room_annotations_favorite", plan)
}

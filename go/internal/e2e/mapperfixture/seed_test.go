package mapperfixture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rubymud/go/internal/e2e/fiveroom"
	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/storage"
)

func TestSeedCreatesEditableFiveRoomFalseExpectation(t *testing.T) {
	runDir := t.TempDir()
	dbPath := filepath.Join(runDir, "mudhost.db")
	result, err := Seed(Options{RunDir: runDir, DBPath: dbPath, MUDHost: "127.0.0.1", MUDPort: 40123})
	if err != nil {
		t.Fatal(err)
	}
	if result.SessionID <= 0 || result.MapSetID <= 0 {
		t.Fatalf("invalid result: %+v", result)
	}

	store, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	active, ok, err := store.GetActiveMapSetID(result.SessionID)
	if err != nil || !ok || active != result.MapSetID {
		t.Fatalf("active=%d ok=%v err=%v, want %d", active, ok, err, result.MapSetID)
	}
	set, err := store.GetMapSet(result.MapSetID)
	if err != nil || !set.Editable {
		t.Fatalf("set=%+v err=%v, want editable", set, err)
	}
	rooms, err := store.ListRooms(result.MapSetID)
	if err != nil || len(rooms) != 5 {
		t.Fatalf("rooms=%d err=%v, want 5", len(rooms), err)
	}

	edges, err := store.ListMapEdges(result.MapSetID)
	if err != nil {
		t.Fatal(err)
	}
	var falseFace bool
	for _, edge := range edges {
		if edge.Kind == storage.EdgeKindCorridor {
			t.Fatalf("seed unexpectedly contains corridor: %+v", edge)
		}
		to, hasTo := edge.To()
		if edge.From() == result.Rooms[5] && edge.Dir == "N" && hasTo && to == result.Rooms[2] {
			falseFace = true
		}
	}
	if !falseFace {
		t.Fatal("seed lacks false derived face 5 --N--> 2")
	}
}

func TestSeedRejectsDatabaseOutsideRunDirectory(t *testing.T) {
	runDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "mudhost.db")
	if _, err := Seed(Options{RunDir: runDir, DBPath: outside, MUDHost: "127.0.0.1", MUDPort: 1}); err == nil {
		t.Fatal("Seed accepted a database outside run directory")
	}
}

func TestSeedReplaysHilloOneWayRoomTextButKeepsDerivedReverseUntilMarked(t *testing.T) {
	runDir := t.TempDir()
	result, err := Seed(Options{
		RunDir: runDir, DBPath: filepath.Join(runDir, "mudhost.db"),
		MUDHost: "127.0.0.1", MUDPort: 40123, OneWayHillo: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(runDir, "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	rooms, err := store.ListRooms(result.MapSetID)
	if err != nil || len(rooms) != 2 {
		t.Fatalf("rooms=%d err=%v, want 2", len(rooms), err)
	}
	if rooms[0].Hint != "Лесистое предгорье" && rooms[1].Hint != "Лесистое предгорье" {
		t.Fatalf("Hillo target missing: %+v", rooms)
	}
	if target := roomByHint(t, rooms, "Лесистое предгорье"); target.Exits != "N S W" || strings.Contains(target.EDirs, `"E"`) {
		t.Fatalf("target exits = %q/%s, want N S W without E", target.Exits, target.EDirs)
	}

	edges, err := store.ListMapEdges(result.MapSetID)
	if err != nil {
		t.Fatal(err)
	}
	wantFrom := result.Rooms[2]
	wantTo := result.Rooms[1]
	for _, edge := range edges {
		to, hasTo := edge.To()
		if edge.From() == wantFrom && edge.Dir == "E" && hasTo && to == wantTo && edge.Passable {
			return
		}
	}
	t.Fatal("derived reverse E face missing before the player marks the rare one-way passage")
}

func TestSeedHiddenHatchCarriesConcealedFacesAndDirectedDelays(t *testing.T) {
	runDir := t.TempDir()
	result, err := Seed(Options{RunDir: runDir, DBPath: filepath.Join(runDir, "mudhost.db"), MUDHost: "127.0.0.1", MUDPort: 40123, HiddenHatch: true})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(runDir, "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	edges, err := store.ListMapEdges(result.MapSetID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"D": "повернуть рычаг", "U": "нажать кнопку"}
	seen := map[string]bool{}
	for _, edge := range edges {
		if command, ok := want[edge.Dir]; ok && edge.Door && edge.OpenCmd == command && edge.OpenDelayMS == 2000 {
			seen[edge.Dir] = true
		}
	}
	if !seen["D"] || !seen["U"] {
		t.Fatalf("delayed directed hatch attrs missing: seen=%v edges=%+v", seen, edges)
	}
	rooms, err := store.ListRooms(result.MapSetID)
	if err != nil {
		t.Fatal(err)
	}
	turn := roomByHint(t, rooms, fiveroom.HatchTurnHint)
	if strings.Contains(turn.EDirs, `"W"`) || turn.Ch&(1<<3) == 0 {
		t.Fatalf("turn must omit printed W but retain physical W connectivity: %+v", turn)
	}
	pipe := roomByHint(t, rooms, "Узкий тоннель")
	if !pipe.Pipe || pipe.EDirs != "[]" || pipe.Ch != (1<<0)|(1<<1) {
		t.Fatalf("legacy pipe shape must carry N/S in ch with empty edirs: %+v", pipe)
	}
}

func roomByHint(t *testing.T, rooms []storage.Room, hint string) storage.Room {
	t.Helper()
	for _, room := range rooms {
		if room.Hint == hint {
			return room
		}
	}
	t.Fatalf("room %q missing", hint)
	return storage.Room{}
}

func TestSeedDoorCorridorSeedsOnlyTheAnchorWithItsDoor(t *testing.T) {
	runDir := t.TempDir()
	result, err := Seed(Options{RunDir: runDir, DBPath: filepath.Join(runDir, "mudhost.db"), MUDHost: "127.0.0.1", MUDPort: 40123, DoorCorridor: true})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(runDir, "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rooms, err := store.ListRooms(result.MapSetID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("door world must seed only the anchor, got %d rooms", len(rooms))
	}
	court := roomByHint(t, rooms, fiveroom.DoorCourtHint)
	if court.Doors != `["E"]` || court.EDirs != `["E"]` {
		t.Fatalf("anchor must record its E door: %+v", court)
	}
	if got := result.Rooms[2]; got.Zone != fiveroom.DoorZone || got.X != 0 || got.Y != 1 || got.L != 0 {
		t.Fatalf("room behind the door = %+v", got)
	}
}

func TestSeedMapDebtsHasCorridorPlacedLeafAndLegacyOverlap(t *testing.T) {
	runDir := t.TempDir()
	result, err := Seed(Options{RunDir: runDir, DBPath: filepath.Join(runDir, "mudhost.db"), MUDHost: "127.0.0.1", MUDPort: 40123, MapDebts: true})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(runDir, "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var corridor storage.MapEdge
	if err := store.DB().Where("map_set_id=? AND kind=? AND from_x=0 AND from_y=0 AND dir='E'", result.MapSetID, storage.EdgeKindCorridor).First(&corridor).Error; err != nil {
		t.Fatalf("Room 1 corridor: %v", err)
	}
	if to, ok := corridor.To(); !ok || to != result.Rooms[2] || !corridor.Passable {
		t.Fatalf("corridor=%+v", corridor)
	}
	layouts, err := store.ListRoomLayouts(result.MapSetID, Zone)
	if err != nil || len(layouts) != 2 {
		t.Fatalf("layouts=%+v err=%v", layouts, err)
	}
	// The annex is a leaf: the browser's delete accepts it.
	before, found, err := store.ApplyTopologyOp(result.MapSetID, storage.TopologyOp{Kind: storage.TopoDeleteLeafRoom, Zone: Zone, X: AnnexCell.X, Y: AnnexCell.Y, L: AnnexCell.L})
	if err != nil || !found {
		t.Fatalf("annex leaf delete found=%v err=%v", found, err)
	}
	if _, err := store.RestoreTopologyBefore(result.MapSetID, before); err != nil {
		t.Fatal(err)
	}
	slim, err := store.ListSlimRooms(result.MapSetID, Zone)
	if err != nil {
		t.Fatal(err)
	}
	onRoomFour := 0
	for _, r := range slim {
		x, y := r.X, r.Y
		if r.PX != nil {
			x, y = *r.PX, *r.PY
		}
		if x == 1 && y == 2 {
			onRoomFour++
		}
	}
	if onRoomFour != 2 {
		t.Fatalf("rooms drawn on Room 4's cell=%d, want the legacy overlap", onRoomFour)
	}
}

func TestSeedNoMapSetWritesParseableSyntheticArchive(t *testing.T) {
	runDir := t.TempDir()
	dbPath := filepath.Join(runDir, "mudhost.db")
	result, err := Seed(Options{RunDir: runDir, DBPath: dbPath, MUDHost: "127.0.0.1", MUDPort: 40123, NoMapSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.SessionID <= 0 || result.MapSetID != 0 || result.ImportArchive != filepath.Join(runDir, ImportArchiveName) {
		t.Fatalf("result = %+v, want a session, no map set and the archive in the run dir", result)
	}
	store, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if sets, err := store.ListMapSets(); err != nil || len(sets) != 0 {
		t.Fatalf("map sets = %+v err=%v, want none", sets, err)
	}
	if _, ok, err := store.GetActiveMapSetID(result.SessionID); err != nil || ok {
		t.Fatalf("active ok=%v err=%v, want none", ok, err)
	}

	data, err := os.ReadFile(result.ImportArchive)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := mapimport.ParseZip(data, "synthetic-glade")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if parsed.Summary.ZoneCount != 1 || parsed.Summary.RoomCount != len(ImportRoomHints) {
		t.Fatalf("summary = %+v, want 1 zone / %d rooms", parsed.Summary, len(ImportRoomHints))
	}
	for i, room := range parsed.Rooms {
		if room.Zone != ImportZone || room.Hint != ImportRoomHints[i] {
			t.Fatalf("room %d = zone %q hint %q, want %q/%q", i, room.Zone, room.Hint, ImportZone, ImportRoomHints[i])
		}
	}
}

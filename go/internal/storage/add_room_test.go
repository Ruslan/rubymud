package storage

import (
	"errors"
	"reflect"
	"sort"
	"testing"

	"rubymud/go/internal/mapimport"
)

// addRoomFixture is a small invented zone: a hall with explicit exits, a
// permissive storeroom (no exit data at all) and one occupied cell south of
// the hall at distance 4 so a long passage can collide with it.
func addRoomFixture(t *testing.T) (*Store, int64) {
	t.Helper()
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "addroom", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Pebble Hall", Desc: "A hall of pebbles.", Exits: "N E", EDirs: `["N","E"]`, Doors: `[]`, Ch: 1 | 4, Fingerprint: "fp-hall"},
		{Zone: "Z", X: 0, Y: 5, Hint: "Quiet Store", EDirs: `[]`, Doors: `[]`},
		{Zone: "Z", X: 4, Y: 0, Hint: "Far Cellar", Desc: "Cold.", Exits: "N", EDirs: `["N"]`, Doors: `[]`, Ch: 1},
		{Zone: "Z", X: -2, Y: 0, Hint: "", Pipe: true, Ch: 3, Exits: "NS", EDirs: `[]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return store, id
}

func addRoomOp(zone string, x, y, l int, dir string, length int, hint, command string) TopologyOp {
	return TopologyOp{Kind: TopoAddRoom, AddRoom: &AddRoomInput{
		Source: EdgeCell{zone, x, y, l}, Dir: dir, Length: length, Hint: hint, Command: command, RecordOrigin: "session:7",
		SeamDir: noSeamDirs,
	}}
}

func roomsSnapshot(t *testing.T, store *Store, id int64) []Room {
	t.Helper()
	rooms, err := store.ListRooms(id)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rooms {
		rooms[i].ID = 0
	}
	return rooms
}

func edgesSnapshot(t *testing.T, store *Store, id int64) []MapEdge {
	t.Helper()
	edges, err := store.ListMapEdges(id)
	if err != nil {
		t.Fatal(err)
	}
	for i := range edges {
		edges[i].ID = 0
	}
	sort.Slice(edges, func(i, j int) bool {
		a, b := edges[i], edges[j]
		if a.FromX != b.FromX {
			return a.FromX < b.FromX
		}
		if a.FromY != b.FromY {
			return a.FromY < b.FromY
		}
		if a.FromL != b.FromL {
			return a.FromL < b.FromL
		}
		if a.Dir != b.Dir {
			return a.Dir < b.Dir
		}
		return a.Kind < b.Kind
	})
	return edges
}

func addRoomFace(t *testing.T, store *Store, id int64, c EdgeCell, dir string) (MapEdge, bool) {
	t.Helper()
	row, ok, err := directionalFaceTx(store.DB(), id, c, dir)
	if err != nil {
		t.Fatal(err)
	}
	return row, ok
}

// The legacy pipe convention comes from the importer: mapimport keeps the
// .mm2 Ch flags as a direction list and packs them with ChMask (N..D = bits
// 0..5), and keeps the raw exits text ("NS"/"EW"), which no direction word
// matches, so edirs stays empty. A created pipe must be that row exactly.
func TestAddRoomPassageWritesLegacyPipeCells(t *testing.T) {
	store, id := addRoomFixture(t)
	legacyNS := mapimport.Room{Ch: []string{"N", "S"}, Exits: "NS"}
	legacyEW := mapimport.Room{Ch: []string{"E", "W"}, Exits: "EW"}

	var res AddRoomResult
	op := addRoomOp("Z", 0, 0, 0, "S", 3, "Echo Room", "")
	op.AddRoom.Result = &res
	before, found, err := store.ApplyTopologyOp(id, op)
	if err != nil || !found {
		t.Fatalf("add room found=%v err=%v", found, err)
	}
	if before.NoOp {
		t.Fatal("add room reported a no-op")
	}
	wantPipes := []EdgeCell{{"Z", 1, 0, 0}, {"Z", 2, 0, 0}}
	if !reflect.DeepEqual(res.Pipes, wantPipes) || res.Target != (EdgeCell{"Z", 3, 0, 0}) || res.SourceExitAdded || !res.HiddenExit {
		t.Fatalf("result=%+v", res)
	}
	for _, c := range wantPipes {
		p := roomAt(t, store, id, c.Zone, c.X, c.Y, c.L)
		if p == nil {
			t.Fatalf("pipe %v missing", c)
		}
		if !p.Pipe || p.Hint != "" || p.Desc != "" || p.EDirs != "[]" || p.Doors != "[]" || p.Tag != nil {
			t.Fatalf("pipe %v = %+v, want a legacy pipe cell", c, p)
		}
		if p.Ch != legacyNS.ChMask() || p.Ch != 3 || p.Exits != legacyNS.Exits {
			t.Fatalf("pipe %v ch=%d exits=%q, want the importer's N|S mask %d and %q", c, p.Ch, p.Exits, legacyNS.ChMask(), legacyNS.Exits)
		}
		if p.Fingerprint != mapimport.Fingerprint("", "", legacyNS.Exits) {
			t.Fatalf("pipe fingerprint=%q", p.Fingerprint)
		}
		if p.IsPlaceholder() {
			t.Fatal("a pipe cell must never be a placeholder")
		}
	}
	target := roomAt(t, store, id, "Z", 3, 0, 0)
	if target == nil || target.Hint != "Echo Room" || target.Desc != "" || target.Exits != "N" || target.EDirs != `["N"]` || target.Ch != 1 || target.Pipe {
		t.Fatalf("placeholder=%+v", target)
	}
	if !target.IsPlaceholder() || target.VerificationState != RoomVerificationProvisional || target.RecordSource != RoomRecordSourceManual || target.RecordOrigin != "session:7" {
		t.Fatalf("placeholder provenance=%+v", target)
	}
	// The hall does not print S: its exits line stays as the game prints it
	// (the tracker keeps matching it), and the passage is a hidden exit.
	if hall := roomAt(t, store, id, "Z", 0, 0, 0); hall.EDirs != `["N","E"]` || hall.Ch != 1|4 {
		t.Fatalf("source exits=%s ch=%d, want them unchanged", hall.EDirs, hall.Ch)
	}
	if face, ok := addRoomFace(t, store, id, EdgeCell{"Z", 0, 0, 0}, "S"); !ok || face.Source != EdgeSourceManual || !face.Passable || face.Phrase != "" {
		t.Fatalf("hall S face = %+v ok=%v, want a hidden manual exit without a phrase", face, ok)
	}
	// The derived chain hall -> pipe -> pipe -> placeholder and back.
	chain := []EdgeCell{{"Z", 0, 0, 0}, {"Z", 1, 0, 0}, {"Z", 2, 0, 0}, {"Z", 3, 0, 0}}
	for i := 0; i+1 < len(chain); i++ {
		fwd, ok := addRoomFace(t, store, id, chain[i], "S")
		if to, has := fwd.To(); !ok || !has || to != chain[i+1] || !fwd.Passable || fwd.Kind != EdgeKindGrid {
			t.Fatalf("face %v S = %+v ok=%v", chain[i], fwd, ok)
		}
		back, ok := addRoomFace(t, store, id, chain[i+1], "N")
		if to, has := back.To(); !ok || !has || to != chain[i] || !back.Passable {
			t.Fatalf("face %v N = %+v ok=%v", chain[i+1], back, ok)
		}
	}

	// An east–west corridor gets the E|W mask, as imported ones do.
	if _, found, err := store.ApplyTopologyOp(id, addRoomOp("Z", 0, 0, 0, "E", 2, "", "")); err != nil || !found {
		t.Fatalf("east passage found=%v err=%v", found, err)
	}
	ew := roomAt(t, store, id, "Z", 0, 1, 0)
	if ew == nil || !ew.Pipe || ew.Ch != legacyEW.ChMask() || ew.Ch != 12 || ew.Exits != "EW" || ew.EDirs != "[]" {
		t.Fatalf("east pipe=%+v", ew)
	}
	if p := roomAt(t, store, id, "Z", 0, 2, 0); p == nil || p.Hint != "" || !p.IsPlaceholder() {
		t.Fatalf("unnamed placeholder=%+v", p)
	}
}

func TestAddRoomUndoRestoresEveryTouchedCellExactly(t *testing.T) {
	store, id := addRoomFixture(t)
	wantRooms := roomsSnapshot(t, store, id)
	wantEdges := edgesSnapshot(t, store, id)
	rev, err := topologyRevisionTx(store.DB(), id)
	if err != nil {
		t.Fatal(err)
	}
	before, found, err := store.ApplyTopologyOp(id, addRoomOp("Z", 0, 0, 0, "S", 3, "Echo Room", ""))
	if err != nil || !found {
		t.Fatalf("add found=%v err=%v", found, err)
	}
	if before.Revision != rev {
		t.Fatalf("before revision=%d, want %d", before.Revision, rev)
	}
	if got, _ := topologyRevisionTx(store.DB(), id); got != rev+1 {
		t.Fatalf("revision after add=%d, want %d", got, rev+1)
	}
	if len(before.Rooms) != 4 {
		t.Fatalf("snapshot rooms=%d, want source + 2 pipes + target", len(before.Rooms))
	}
	if applied, err := store.RestoreTopologyBeforeAtRevision(id, before, rev+1); err != nil || !applied {
		t.Fatalf("undo applied=%v err=%v", applied, err)
	}
	if got := roomsSnapshot(t, store, id); !reflect.DeepEqual(got, wantRooms) {
		t.Fatalf("rooms after undo differ:\n got %+v\nwant %+v", got, wantRooms)
	}
	if got := edgesSnapshot(t, store, id); !reflect.DeepEqual(got, wantEdges) {
		t.Fatalf("edges after undo differ:\n got %+v\nwant %+v", got, wantEdges)
	}
}

func TestAddRoomWithCommandWritesHiddenExitWithPhraseAndKeepsSourceText(t *testing.T) {
	store, id := addRoomFixture(t)
	wantRooms := roomsSnapshot(t, store, id)
	wantEdges := edgesSnapshot(t, store, id)
	hallBefore := roomAt(t, store, id, "Z", 0, 0, 0)
	var res AddRoomResult
	op := addRoomOp("Z", 0, 0, 0, "D", 1, "", "  pull lever  ")
	op.AddRoom.Result = &res
	before, found, err := store.ApplyTopologyOp(id, op)
	if err != nil || !found {
		t.Fatalf("add found=%v err=%v", found, err)
	}
	if !res.HiddenExit || res.SourceExitAdded || res.Target != (EdgeCell{"Z", 0, 0, -1}) || len(res.Pipes) != 0 {
		t.Fatalf("result=%+v", res)
	}
	hall := roomAt(t, store, id, "Z", 0, 0, 0)
	if hall.Exits != hallBefore.Exits || hall.EDirs != hallBefore.EDirs || hall.Ch != hallBefore.Ch || hall.Fingerprint != hallBefore.Fingerprint {
		t.Fatalf("source room text changed: %+v", hall)
	}
	face, ok := addRoomFace(t, store, id, EdgeCell{"Z", 0, 0, 0}, "D")
	if to, has := face.To(); !ok || face.Source != EdgeSourceManual || !face.Passable || face.Phrase != "pull lever" || !has || to != (EdgeCell{"Z", 0, 0, -1}) {
		t.Fatalf("down face=%+v ok=%v", face, ok)
	}
	back, ok := addRoomFace(t, store, id, EdgeCell{"Z", 0, 0, -1}, "U")
	if to, has := back.To(); !ok || !back.Passable || back.Phrase != "" || !has || to != (EdgeCell{"Z", 0, 0, 0}) {
		t.Fatalf("up face=%+v ok=%v", back, ok)
	}
	if p := roomAt(t, store, id, "Z", 0, 0, -1); p == nil || p.Exits != "U" || !p.IsPlaceholder() {
		t.Fatalf("placeholder=%+v", p)
	}
	// One undo takes the room, the hidden exit and its phrase back.
	if applied, err := store.RestoreTopologyBefore(id, before); err != nil || !applied {
		t.Fatalf("undo applied=%v err=%v", applied, err)
	}
	if got := roomsSnapshot(t, store, id); !reflect.DeepEqual(got, wantRooms) {
		t.Fatalf("rooms after undo differ")
	}
	if got := edgesSnapshot(t, store, id); !reflect.DeepEqual(got, wantEdges) {
		t.Fatalf("edges after undo differ:\n got %+v\nwant %+v", got, wantEdges)
	}
}

func TestAddRoomRefusalsWriteNothing(t *testing.T) {
	store, id := addRoomFixture(t)
	stale := int64(99)
	cases := []struct {
		name string
		op   TopologyOp
		want error
	}{
		{"missing source", addRoomOp("Z", 9, 9, 0, "S", 1, "", ""), ErrAddRoomSourceMissing},
		{"pipe source", addRoomOp("Z", -2, 0, 0, "S", 1, "", ""), ErrAddRoomSourcePipe},
		{"occupied neighbour", addRoomOp("Z", 0, 0, 0, "N", 2, "", ""), ErrAddRoomOccupied},
		{"occupied target", addRoomOp("Z", 0, 0, 0, "S", 4, "", ""), ErrAddRoomOccupied},
		{"occupied mid-line", addRoomOp("Z", 0, 0, 0, "S", 6, "", ""), ErrAddRoomOccupied},
		{"zero length", addRoomOp("Z", 0, 0, 0, "S", 0, "", ""), ErrAddRoomLength},
		{"too long", addRoomOp("Z", 0, 0, 0, "S", 31, "", ""), ErrAddRoomLength},
		{"long diagonal", addRoomOp("Z", 0, 0, 0, "NE", 2, "", ""), ErrAddRoomLongNotFlat},
		{"long vertical", addRoomOp("Z", 0, 0, 0, "U", 2, "", ""), ErrAddRoomLongNotFlat},
		{"unknown dir", addRoomOp("Z", 0, 0, 0, "X", 1, "", ""), ErrAddRoomBadDirection},
		{"command on long passage", addRoomOp("Z", 0, 0, 0, "S", 2, "", "swim"), ErrAddRoomLongCommand},
		{"control char in name", addRoomOp("Z", 0, 0, 0, "S", 1, "a\nb", ""), ErrAddRoomHint},
		{"name too long", addRoomOp("Z", 0, 0, 0, "S", 1, string(make([]rune, AddRoomMaxHint+1)), ""), ErrAddRoomHint},
	}
	staleOp := addRoomOp("Z", 0, 0, 0, "S", 1, "", "")
	staleOp.AddRoom.ExpectedRevision = &stale
	cases = append(cases, struct {
		name string
		op   TopologyOp
		want error
	}{"stale revision", staleOp, ErrAddRoomStaleRevision})

	wantRooms := roomsSnapshot(t, store, id)
	wantEdges := edgesSnapshot(t, store, id)
	rev, _ := topologyRevisionTx(store.DB(), id)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := store.ApplyTopologyOp(id, tc.op); !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
		})
	}
	if got := roomsSnapshot(t, store, id); !reflect.DeepEqual(got, wantRooms) {
		t.Fatal("a refused add wrote rooms")
	}
	if got := edgesSnapshot(t, store, id); !reflect.DeepEqual(got, wantEdges) {
		t.Fatal("a refused add wrote edges")
	}
	if got, _ := topologyRevisionTx(store.DB(), id); got != rev {
		t.Fatalf("revision moved on refusals: %d -> %d", rev, got)
	}
	current := rev
	okOp := addRoomOp("Z", 0, 0, 0, "S", 1, "", "")
	okOp.AddRoom.ExpectedRevision = &current
	if _, found, err := store.ApplyTopologyOp(id, okOp); err != nil || !found {
		t.Fatalf("current revision add found=%v err=%v", found, err)
	}
}

func TestAddRoomRefusesAFaceTheFaceOwnerAlreadyClaims(t *testing.T) {
	store, id := addRoomFixture(t)
	// An exact corridor already owns the store's east face and names another
	// endpoint: a new room east of the store would be unreachable by that face.
	if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoAutorecordRoom, Autorecord: &AutorecordInput{
		Source: EdgeCell{"Z", 0, 5, 0}, Target: EdgeCell{"Z", 7, 7, 0}, Dir: "E", Command: "e",
		Fields:        RoomFields{Hint: strPtr("Odd Nook"), Desc: strPtr("Nook."), Exits: strPtr("W")},
		RecordBatchID: "b1",
	}}); err != nil || !found {
		t.Fatalf("autorecord found=%v err=%v", found, err)
	}
	if _, _, err := store.ApplyTopologyOp(id, addRoomOp("Z", 0, 5, 0, "E", 1, "", "")); !errors.Is(err, ErrAddRoomFaceTaken) {
		t.Fatalf("add through a corridor face err=%v, want ErrAddRoomFaceTaken", err)
	}
}

func TestPlaceholderIsFilledByRoomTextButARealRoomIsNot(t *testing.T) {
	store, id := addRoomFixture(t)
	if _, found, err := store.ApplyTopologyOp(id, addRoomOp("Z", 0, 0, 0, "S", 2, "", "")); err != nil || !found {
		t.Fatalf("add found=%v err=%v", found, err)
	}
	// OBS: an autorecord into the placeholder fills it and keeps the pipe chain.
	_, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoAutorecordRoom, Autorecord: &AutorecordInput{
		Source: EdgeCell{"Z", 0, 0, 0}, Target: EdgeCell{"Z", 2, 0, 0}, Dir: "S", Command: "s",
		Fields:        RoomFields{Hint: strPtr("Mossy Grotto"), Desc: strPtr("Moss everywhere."), Exits: strPtr("N E")},
		RecordBatchID: "obs-1", RecordOrigin: "session:7",
	}})
	if err != nil || !found {
		t.Fatalf("autorecord into placeholder found=%v err=%v", found, err)
	}
	filled := roomAt(t, store, id, "Z", 2, 0, 0)
	if filled.Hint != "Mossy Grotto" || filled.Desc != "Moss everywhere." || filled.IsPlaceholder() || filled.RecordSource != EdgeSourceAutorecord || filled.RecordBatchID != "obs-1" {
		t.Fatalf("filled=%+v", filled)
	}
	if face, ok := addRoomFace(t, store, id, EdgeCell{"Z", 0, 0, 0}, "S"); !ok || face.Kind != EdgeKindGrid {
		t.Fatalf("the fill must keep the derived pipe chain, source face=%+v", face)
	}
	// A real room is still a refusal.
	_, _, err = store.ApplyTopologyOp(id, TopologyOp{Kind: TopoAutorecordRoom, Autorecord: &AutorecordInput{
		Source: EdgeCell{"Z", 0, 0, 0}, Target: EdgeCell{"Z", 2, 0, 0}, Dir: "S", Command: "s",
		Fields:        RoomFields{Hint: strPtr("Other"), Desc: strPtr("Other."), Exits: strPtr("N")},
		RecordBatchID: "obs-2",
	}})
	if err == nil {
		t.Fatal("autorecord over a real room was accepted")
	}

	// «Обновить комнату»: an upsert with a description confirms a placeholder;
	// a name alone does not.
	if _, found, err := store.ApplyTopologyOp(id, addRoomOp("Z", 0, 0, 0, "E", 1, "", "")); err != nil || !found {
		t.Fatalf("second add found=%v err=%v", found, err)
	}
	if _, _, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Z", X: 0, Y: 1, Fields: RoomFields{Hint: strPtr("Named only")}}); err != nil {
		t.Fatal(err)
	}
	if p := roomAt(t, store, id, "Z", 0, 1, 0); !p.IsPlaceholder() {
		t.Fatal("a name alone confirmed the placeholder")
	}
	if _, _, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Z", X: 0, Y: 1, Fields: RoomFields{Hint: strPtr("Reed Bank"), Desc: strPtr("Reeds."), Exits: strPtr("W")}}); err != nil {
		t.Fatal(err)
	}
	if p := roomAt(t, store, id, "Z", 0, 1, 0); p.IsPlaceholder() || p.VerificationState != RoomVerificationVerified {
		t.Fatalf("recorded placeholder=%+v", p)
	}
}

// An imported seam whose command reads as the direction already is the
// passage that way: the tracker predicts it before the grid, so a new grid
// face there would be routed and never confirmed. Refused; a seam reading as
// another direction (or no direction) does not block.
func TestAddRoomRefusesADirectionAPassableSeamAlreadyTakes(t *testing.T) {
	store := newMapperTestStore(t)
	tag := 3
	id, err := store.CreateMapSet(MapSetInput{Name: "seam", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Pebble Hall", Desc: "A hall of pebbles.", Exits: "N", EDirs: `["N"]`, Doors: `[]`, Ch: 1},
		{Zone: "Other", X: 7, Y: 7, Tag: &tag, Hint: "Far Quay", Desc: "Ropes.", Exits: "", EDirs: `[]`, Doors: `[]`},
	}, LegacySeams: []LegacySeamDraft{{From: EdgeCell{Zone: "Z"}, Entries: []string{"Other|на юг|3", "Other|lift|3"}}}})
	if err != nil {
		t.Fatal(err)
	}
	// A test reading of seam commands (the session passes mapper.SeamDir).
	seamDir := func(cmd string) string {
		if cmd == "на юг" {
			return "S"
		}
		return ""
	}
	op := addRoomOp("Z", 0, 0, 0, "S", 3, "", "")
	op.AddRoom.SeamDir = seamDir
	_, _, err = store.ApplyTopologyOp(id, op)
	var refusal *AddRoomRefusal
	if !errors.Is(err, ErrAddRoomFaceTaken) || !errors.As(err, &refusal) || refusal.Dir != "S" || refusal.Cell != (EdgeCell{Zone: "Z"}) {
		t.Fatalf("add S beside a southern seam err = %v, want ErrAddRoomFaceTaken on Z (0,0,0) S", err)
	}
	if rooms, _ := store.ListRooms(id); len(rooms) != 2 {
		t.Fatalf("a refused add wrote rooms: %d", len(rooms))
	}
	op = addRoomOp("Z", 0, 0, 0, "W", 3, "", "")
	op.AddRoom.SeamDir = seamDir
	if _, found, err := store.ApplyTopologyOp(id, op); err != nil || !found {
		t.Fatalf("add W (no seam that way) found=%v err=%v", found, err)
	}
}

// noSeamDirs reads no seam command as a direction (the fixtures have none
// that matter; the session passes mapper.SeamDir).
func noSeamDirs(string) string { return "" }

// The seam guard is not optional: a TopoAddRoom that does not say how seam
// commands read is a programming error, refused before anything is written.
func TestAddRoomWithoutASeamReaderIsRefused(t *testing.T) {
	store, id := addRoomFixture(t)
	op := addRoomOp("Z", 0, 0, 0, "S", 1, "", "")
	op.AddRoom.SeamDir = nil
	if _, _, err := store.ApplyTopologyOp(id, op); !errors.Is(err, ErrAddRoomNoSeamReader) {
		t.Fatalf("err = %v, want ErrAddRoomNoSeamReader", err)
	}
	if rooms, _ := store.ListRooms(id); len(rooms) != 4 {
		t.Fatalf("rooms after the refusal = %d", len(rooms))
	}
	if _, err := NormalizeTopologyOp(op); !errors.Is(err, ErrAddRoomNoSeamReader) {
		t.Fatalf("normalize err = %v", err)
	}
}

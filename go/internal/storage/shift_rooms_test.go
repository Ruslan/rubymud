package storage

import (
	"errors"
	"reflect"
	"sort"
	"testing"

	"rubymud/go/internal/mapimport"
)

// shiftFixture is an invented hamlet in zone "Vale" (N = x-1, E = y+1):
//
//	(0,0) Ash Gate  — E — (0,1) Birch Court — E — (0,2) Cedar Nook
//	                         | S
//	(2,0) Elm Path  — E — (2,1) Fern Hall      (1,1) Dune Steps
//
// Ash Gate and Elm Path stay; Birch Court, Cedar Nook, Dune Steps and Fern Hall
// are the far side that moves. Zone "Hill" holds one room, Lookout, joined to the
// hamlet only by portals and an imported seam.
func shiftFixture(t *testing.T) (*Store, int64) {
	t.Helper()
	store := newMapperTestStore(t)
	tag := 7
	id, err := store.CreateMapSet(MapSetInput{Name: "shift", Rooms: []Room{
		{Zone: "Vale", X: 0, Y: 0, Hint: "Ash Gate", Desc: "Ash.", Exits: "E", EDirs: `["E"]`, Doors: `["E"]`, Ch: 4, Fingerprint: "fp-ash"},
		{Zone: "Vale", X: 0, Y: 1, Hint: "Birch Court", Desc: "Birch.", Exits: "S E W", EDirs: `["S","E","W"]`, Doors: `[]`, Ch: 2 | 4 | 8, Fingerprint: "fp-birch"},
		{Zone: "Vale", X: 0, Y: 2, Hint: "Cedar Nook", Desc: "Cedar.", Exits: "W", EDirs: `["W"]`, Doors: `[]`, Ch: 8, Tag: &tag, MutableExits: `["N"]`, Fingerprint: "fp-cedar"},
		{Zone: "Vale", X: 1, Y: 1, Hint: "Dune Steps", Desc: "Dune.", Exits: "N", EDirs: `["N"]`, Doors: `[]`, Ch: 1, Fingerprint: "fp-dune"},
		{Zone: "Vale", X: 2, Y: 0, Hint: "Elm Path", Desc: "Elm.", Exits: "E", EDirs: `["E"]`, Doors: `[]`, Ch: 4, Fingerprint: "fp-elm"},
		{Zone: "Vale", X: 2, Y: 1, Hint: "Fern Hall", Desc: "Fern.", Exits: "W", EDirs: `["W"]`, Doors: `[]`, Ch: 8, Fingerprint: "fp-fern"},
		{Zone: "Hill", X: 0, Y: 0, Hint: "Lookout", Desc: "High.", Exits: "", EDirs: `[]`, Doors: `[]`, Fingerprint: "fp-look"},
	}, LegacySeams: []LegacySeamDraft{{From: EdgeCell{Zone: "Hill"}, Entries: []string{"Vale|climb down|7"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return store, id
}

func shiftApply(store *Store, id int64, in ShiftRoomsInput) (TopologyBefore, ShiftRoomsPlan, error) {
	var plan ShiftRoomsPlan
	in.Result = &plan
	before, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoShiftRooms, Shift: &in})
	if err == nil && !found {
		err = errors.New("not found")
	}
	return before, plan, err
}

func mustWriteOp(t *testing.T, store *Store, id int64, op TopologyOp) {
	t.Helper()
	if _, found, err := store.ApplyTopologyOp(id, op); err != nil || !found {
		t.Fatalf("%s: found=%v err=%v", op.Kind, found, err)
	}
}

func roomAtCell(t *testing.T, store *Store, id int64, zone string, x, y, l int) *Room {
	t.Helper()
	var r Room
	if err := store.DB().Where("map_set_id=? AND zone=? AND x=? AND y=? AND l=?", id, zone, x, y, l).First(&r).Error; err != nil {
		return nil
	}
	return &r
}

func faceAt(t *testing.T, store *Store, id int64, zone string, x, y, l int, dir string) (MapEdge, bool) {
	t.Helper()
	return addRoomFace(t, store, id, EdgeCell{zone, x, y, l}, dir)
}

type shiftState struct {
	Rooms       []Room
	Edges       []MapEdge
	Annotations []RoomAnnotation
	Inhabitants []RoomInhabitant
	Layouts     []RoomLayout
	Images      []RoomImage
	Set         MapSet
}

// fullState reads every table a shift can touch, rows sorted by id (layouts by
// key), so an undo can be compared with the state before it field for field.
func fullState(t *testing.T, store *Store, id int64) shiftState {
	t.Helper()
	var s shiftState
	db := store.DB()
	for _, q := range []struct {
		dst   any
		order string
	}{{&s.Rooms, "id"}, {&s.Edges, "id"}, {&s.Annotations, "id"}, {&s.Inhabitants, "id"}, {&s.Layouts, "zone,x,y,l"}} {
		if err := db.Where("map_set_id=?", id).Order(q.order).Find(q.dst).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Where("room_id IN (SELECT id FROM rooms WHERE map_set_id=?)", id).Order("id").Find(&s.Images).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s.Set, id).Error; err != nil {
		t.Fatal(err)
	}
	s.Set.TopologyRevision = 0
	return s
}

// dressShiftFixture adds one of everything a cell carries.
func dressShiftFixture(t *testing.T, store *Store, id int64) {
	t.Helper()
	// A door with an opening command on Ash Gate's face toward the far side: a
	// hand-drawn row (attributes make the face manual).
	openCmd := "unbar gate"
	mustWriteOp(t, store, id, TopologyOp{Kind: TopoSetEdgeAttrs, Zone: "Vale", X: 0, Y: 0, Dir: "E", Attrs: EdgeAttrPatch{OpenCmd: &openCmd}})
	// An exact corridor Elm Path → Fern Hall, as OBS records it.
	to := EdgeCell{"Vale", 2, 1, 0}
	corridor := MapEdge{MapSetID: id, Kind: EdgeKindCorridor, Source: EdgeSourceAutorecord, Passable: true,
		FromZone: "Vale", FromX: 2, FromY: 0, Dir: "E", Command: "e", EdgeAttrs: EdgeAttrs{Weight: 1}}
	corridor.SetTo(&to)
	if err := store.DB().Where("map_set_id=? AND from_zone='Vale' AND from_x=2 AND from_y=0 AND dir='E'", id).Delete(&MapEdge{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.DB().Create(&corridor).Error; err != nil {
		t.Fatal(err)
	}
	// Portals both ways between the far side and the hill.
	mustWriteOp(t, store, id, TopologyOp{Kind: TopoCreatePortal, Zone: "Hill", Portal: &PortalTarget{Zone: "Vale", X: 0, Y: 2}, PortalCommand: "jump"})
	mustWriteOp(t, store, id, TopologyOp{Kind: TopoCreatePortal, Zone: "Vale", X: 1, Y: 1, Portal: &PortalTarget{Zone: "Hill"}, PortalCommand: "climb"})
	// A hidden exit inside the far side.
	mustWriteOp(t, store, id, TopologyOp{Kind: TopoAddManualEdge, Zone: "Vale", X: 2, Y: 1, Dir: "N", OneWay: true})
	// Knowledge on a moved room (with a bookmark), on a staying room, and a death
	// trap on an empty cell beside Cedar Nook only.
	note, yes, label := "Cedar smells of rain.", true, "Nook"
	if _, err := store.UpsertRoomAnnotation(id, "Vale", 0, 2, 0, AnnotationFields{Note: &note, Favorite: &yes, FavoriteLabel: &label}); err != nil {
		t.Fatal(err)
	}
	gate := "Mind the gate."
	if _, err := store.UpsertRoomAnnotation(id, "Vale", 0, 0, 0, AnnotationFields{Hazard: &gate}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertRoomAnnotation(id, "Vale", -1, 2, 0, AnnotationFields{DT: &yes}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRoomInhabitant(id, EdgeCell{"Vale", 1, 1, 0}, RoomInhabitantFields{InhabitantFields: InhabitantFields{Name: "Sand Hermit", Kind: "npc"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Vale", X: 2, Y: 1, DisplayX: 4, DisplayY: 1}}); err != nil {
		t.Fatal(err)
	}
	birch := roomAtCell(t, store, id, "Vale", 0, 1, 0)
	if err := store.DB().Create(&RoomImage{RoomID: birch.ID, FullPath: "img/birch.png"}).Error; err != nil {
		t.Fatal(err)
	}
}

func farSide() []ZoneCoord {
	return []ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}, {X: 1, Y: 1}, {X: 2, Y: 1}}
}

func TestShiftRoomsMovesEveryCoordinateKeyedRowAndFillsTheGapWithLegacyPipes(t *testing.T) {
	store, id := shiftFixture(t)
	dressShiftFixture(t, store, id)
	birchID := roomAtCell(t, store, id, "Vale", 0, 1, 0).ID

	_, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 2, RecordOrigin: "session:3"})
	if err != nil {
		t.Fatal(err)
	}

	// Rooms: the same rows (ids kept) two cells east.
	for _, c := range []struct {
		x, y int
		hint string
	}{{0, 3, "Birch Court"}, {0, 4, "Cedar Nook"}, {1, 3, "Dune Steps"}, {2, 3, "Fern Hall"}, {0, 0, "Ash Gate"}, {2, 0, "Elm Path"}} {
		if r := roomAtCell(t, store, id, "Vale", c.x, c.y, 0); r == nil || r.Hint != c.hint || r.Pipe {
			t.Fatalf("(%d,%d) = %+v, want %s", c.x, c.y, r, c.hint)
		}
	}
	if r := roomAtCell(t, store, id, "Vale", 0, 3, 0); r.ID != birchID {
		t.Fatalf("Birch Court id %d, was %d: the row must move, not be re-created", r.ID, birchID)
	}
	if r := roomAtCell(t, store, id, "Vale", 0, 4, 0); r.MutableExits != `["N"]` || r.Tag == nil || *r.Tag != 7 {
		t.Fatalf("Cedar Nook lost its columns: %+v", r)
	}
	if r := roomAtCell(t, store, id, "Vale", 1, 1, 0); r != nil {
		t.Fatalf("Dune Steps' old cell still holds %+v", r)
	}

	// Pipes: the two cells of each stretched passage, byte-for-byte the importer's.
	wantPipes := []ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}, {X: 2, Y: 1}, {X: 2, Y: 2}}
	if !reflect.DeepEqual(plan.Pipes, wantPipes) {
		t.Fatalf("plan pipes = %+v, want %+v", plan.Pipes, wantPipes)
	}
	for _, c := range wantPipes {
		r := roomAtCell(t, store, id, "Vale", c.X, c.Y, c.L)
		if r == nil || !r.Pipe || r.Ch != 12 || r.Exits != "EW" || r.EDirs != "[]" || r.Doors != "[]" || r.Hint != "" || r.Desc != "" ||
			r.Fingerprint != mapimport.Fingerprint("", "", "EW") || r.IsPlaceholder() || r.RecordOrigin != "session:3" {
			t.Fatalf("pipe at %+v = %+v", c, r)
		}
	}
	if len(plan.Passages) != 2 || plan.Passages[0].Stay != (ZoneCoord{}) || plan.Passages[0].Moved != (ZoneCoord{X: 0, Y: 1}) {
		t.Fatalf("passages = %+v", plan.Passages)
	}

	// Ash Gate's hand-drawn face keeps its door and opening command and now
	// leads into the first corridor cell; the corridor leads on to Birch Court.
	face, ok := faceAt(t, store, id, "Vale", 0, 0, 0, "E")
	if to, has := face.To(); !ok || face.Source != EdgeSourceManual || face.OpenCmd != "unbar gate" || !face.Door || !has || to != (EdgeCell{"Vale", 0, 1, 0}) {
		t.Fatalf("Ash Gate E = %+v (ok=%v)", face, ok)
	}
	for _, step := range []struct {
		x, y int
		dir  string
		tx   int
		ty   int
	}{{0, 1, "E", 0, 2}, {0, 2, "E", 0, 3}, {0, 3, "W", 0, 2}, {0, 2, "W", 0, 1}, {0, 1, "W", 0, 0}} {
		f, ok := faceAt(t, store, id, "Vale", step.x, step.y, 0, step.dir)
		if to, has := f.To(); !ok || !f.Passable || !has || to != (EdgeCell{"Vale", step.tx, step.ty, 0}) {
			t.Fatalf("(%d,%d) %s = %+v ok=%v", step.x, step.y, step.dir, f, ok)
		}
	}
	// The exact corridor keeps its recorded landing: Fern Hall, wherever it is.
	corr, ok := faceAt(t, store, id, "Vale", 2, 0, 0, "E")
	if to, has := corr.To(); !ok || corr.Kind != EdgeKindCorridor || corr.Command != "e" || !has || to != (EdgeCell{"Vale", 2, 3, 0}) {
		t.Fatalf("Elm Path corridor = %+v", corr)
	}
	// The hidden exit inside the far side moved whole.
	hidden, ok := faceAt(t, store, id, "Vale", 2, 3, 0, "N")
	if to, has := hidden.To(); !ok || hidden.Source != EdgeSourceManual || !has || to != (EdgeCell{"Vale", 1, 3, 0}) {
		t.Fatalf("hidden exit = %+v", hidden)
	}
	if _, ok := faceAt(t, store, id, "Vale", 2, 1, 0, "N"); ok {
		t.Fatal("the hidden exit stayed behind on the corridor cell")
	}
	// Portals, both ends, and the imported seam's resolved target.
	edges, _ := store.ListMapEdges(id)
	var portalIn, portalOut, seam bool
	for _, e := range edges {
		if e.Kind != EdgeKindSeam {
			continue
		}
		to, _ := e.To()
		switch {
		case e.FromZone == "Hill" && e.Command == "jump":
			portalIn = to == EdgeCell{"Vale", 0, 4, 0}
		case e.FromZone == "Hill" && e.Command == "climb down":
			seam = to == EdgeCell{"Vale", 0, 4, 0} && e.TargetTag != nil && *e.TargetTag == 7
		case e.FromZone == "Vale" && e.Command == "climb":
			portalOut = e.From() == EdgeCell{"Vale", 1, 3, 0} && to == EdgeCell{"Hill", 0, 0, 0}
		}
	}
	if !portalIn || !portalOut || !seam {
		t.Fatalf("portal in=%v out=%v seam=%v: %+v", portalIn, portalOut, seam, edges)
	}
	if plan.Portals != 3 {
		t.Fatalf("plan portals = %d, want 3", plan.Portals)
	}

	// Overlays.
	if a, ok, _ := store.GetRoomAnnotation(id, "Vale", 0, 4, 0); !ok || a.Note != "Cedar smells of rain." || !a.Favorite || a.FavoriteLabel != "Nook" {
		t.Fatalf("Cedar Nook's knowledge = %+v ok=%v", a, ok)
	}
	if a, ok, _ := store.GetRoomAnnotation(id, "Vale", -1, 4, 0); !ok || !a.DT {
		t.Fatal("the death trap beside Cedar Nook did not follow it")
	}
	if a, ok, _ := store.GetRoomAnnotation(id, "Vale", 0, 0, 0); !ok || a.Hazard != "Mind the gate." {
		t.Fatal("Ash Gate's hazard moved")
	}
	if plan.Annotations != 2 || plan.Inhabitants != 1 || plan.Layouts != 1 {
		t.Fatalf("plan overlays = %+v", plan)
	}
	if views, _ := store.ListRoomInhabitants(id, EdgeCell{"Vale", 1, 3, 0}); len(views) != 1 || views[0].Name != "Sand Hermit" {
		t.Fatalf("inhabitants at Dune Steps = %+v", views)
	}
	layouts, _ := store.ListRoomLayouts(id, "Vale")
	if len(layouts) != 1 || layouts[0].X != 2 || layouts[0].Y != 3 || layouts[0].DisplayX != 4 || layouts[0].DisplayY != 3 {
		t.Fatalf("layouts = %+v", layouts)
	}
	var img RoomImage
	if err := store.DB().Where("room_id=?", birchID).First(&img).Error; err != nil {
		t.Fatalf("Birch Court's image: %v", err)
	}
	// The fixture's counters start at 0 (CreateMapSet keeps the caller's);
	// the shift adds its corridor cells to whatever they say.
	var set MapSet
	store.DB().First(&set, id)
	if set.RoomCount != 4 {
		t.Fatalf("room_count = %d, want +4 corridor cells", set.RoomCount)
	}
}

func TestShiftRoomsUndoRestoresTheExactPriorState(t *testing.T) {
	store, id := shiftFixture(t)
	dressShiftFixture(t, store, id)
	want := fullState(t, store, id)
	revBefore := shiftRevision(t, store, id)

	before, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 3})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Revision != revBefore+1 || before.Revision != revBefore || before.Shift == nil {
		t.Fatalf("revision %d → plan %d, before %+v", revBefore, plan.Revision, before.Revision)
	}
	// An agent writes a note on the moved Birch Court before the undo: it goes
	// back with the room.
	note := "Written after the stretch."
	if _, err := store.UpsertRoomAnnotation(id, "Vale", 0, 4, 0, AnnotationFields{Note: &note}); err != nil {
		t.Fatal(err)
	}
	if applied, err := store.RestoreTopologyBeforeAtRevision(id, before, before.Revision+1); err != nil || !applied {
		t.Fatalf("undo applied=%v err=%v", applied, err)
	}
	got := fullState(t, store, id)
	var later RoomAnnotation
	for i, a := range got.Annotations {
		if a.Note == note {
			later = a
			got.Annotations = append(got.Annotations[:i], got.Annotations[i+1:]...)
			break
		}
	}
	if later.X != 0 || later.Y != 1 {
		t.Fatalf("the note written after the stretch stayed at (%d,%d), want Birch Court's old cell", later.X, later.Y)
	}
	for _, part := range []struct {
		name      string
		got, want any
	}{{"rooms", got.Rooms, want.Rooms}, {"edges", got.Edges, want.Edges}, {"annotations", got.Annotations, want.Annotations},
		{"inhabitants", got.Inhabitants, want.Inhabitants}, {"layouts", got.Layouts, want.Layouts}, {"images", got.Images, want.Images}, {"set", got.Set, want.Set}} {
		if !reflect.DeepEqual(part.got, part.want) {
			t.Fatalf("%s after undo differ:\n got %+v\nwant %+v", part.name, part.got, part.want)
		}
	}
}

func TestShiftRoomsExtendsAnExistingPipeRunAndMovesPipesInsideTheSet(t *testing.T) {
	store := newMapperTestStore(t)
	// Gate (0,0) — pipe (0,1) — pipe (0,2) — Tower (0,3) — pipe (0,4) — Keep (0,5).
	id, err := store.CreateMapSet(MapSetInput{Name: "pipes", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Gate", EDirs: `["E"]`, Doors: `[]`, Ch: 4},
		{Zone: "Z", X: 0, Y: 1, Pipe: true, Ch: 12, Exits: "EW", EDirs: `[]`, Doors: `[]`},
		{Zone: "Z", X: 0, Y: 2, Pipe: true, Ch: 12, Exits: "EW", EDirs: `[]`, Doors: `[]`},
		{Zone: "Z", X: 0, Y: 3, Hint: "Tower", EDirs: `["E","W"]`, Doors: `[]`, Ch: 12},
		{Zone: "Z", X: 0, Y: 4, Pipe: true, Ch: 12, Exits: "EW", EDirs: `[]`, Doors: `[]`},
		{Zone: "Z", X: 0, Y: 5, Hint: "Keep", EDirs: `["W"]`, Doors: `[]`, Ch: 8},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// Stretch the corridor between the second pipe and the Tower: the Tower,
	// its pipe and the Keep move.
	_, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{X: 0, Y: 2}, Dir: "E", Distance: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.Moved, []ZoneCoord{{X: 0, Y: 3}, {X: 0, Y: 4}, {X: 0, Y: 5}}) {
		t.Fatalf("moved = %+v", plan.Moved)
	}
	if len(plan.Passages) != 1 || !plan.Passages[0].Extended {
		t.Fatalf("passages = %+v, want one extended run", plan.Passages)
	}
	for y, want := range []string{"Gate", "", "", "", "", "Tower", "", "Keep"} {
		r := roomAtCell(t, store, id, "Z", 0, y, 0)
		if r == nil || r.Hint != want || r.Pipe != (want == "") {
			t.Fatalf("(0,%d) = %+v, want %q", y, r, want)
		}
	}
}

func TestShiftRoomsQuickFormFollowsStairsAndRefusesALoop(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "quick", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Near", EDirs: `["E","S"]`, Doors: `[]`, Ch: 4 | 2},
		{Zone: "Z", X: 0, Y: 1, Hint: "Far", EDirs: `["W","U"]`, Doors: `[]`, Ch: 8 | 16},
		{Zone: "Z", X: 0, Y: 1, L: 1, Hint: "Loft", EDirs: `["D"]`, Doors: `[]`, Ch: 32},
		{Zone: "Z", X: 1, Y: 0, Hint: "Yard", EDirs: `["N"]`, Doors: `[]`, Ch: 1},
		// A room beside the far side with no passage to it: it stays.
		{Zone: "Z", X: 1, Y: 1, Hint: "Shed", EDirs: `["S"]`, Doors: `[]`, Ch: 2},
	}})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := store.PreviewShiftRooms(id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{}, Dir: "E", Distance: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.Moved, []ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 1, L: 1}}) {
		t.Fatalf("moved = %+v, want the far room and the loft above it", plan.Moved)
	}
	// Close a loop: the Shed now reaches the Yard, the Yard the Near room, and
	// the Far room the Shed.
	mustWriteOp(t, store, id, TopologyOp{Kind: TopoLink, Zone: "Z", X: 0, Y: 1, Dir: "S"})
	mustWriteOp(t, store, id, TopologyOp{Kind: TopoLink, Zone: "Z", X: 1, Y: 1, Dir: "W"})
	// The write refuses the loop unless the fallback to the line is asked for.
	_, _, err = shiftApply(store, id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{}, Dir: "E", Distance: 1})
	var ref *ShiftRefusal
	if !errors.Is(err, ErrShiftLoop) || !errors.As(err, &ref) || len(ref.Cells) != 2 {
		t.Fatalf("loop err = %v", err)
	}
	// The preview plans the fallback: every room beyond the line between Near
	// and Far, on both floors; the Shed's passage to the Yard is stretched too.
	plan, err = store.PreviewShiftRooms(id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{}, Dir: "E", Distance: 1})
	if err != nil || !plan.LineFallback {
		t.Fatalf("fallback preview: %+v err %v", plan, err)
	}
	if want := []ZoneCoord{{X: 0, Y: 1}, {X: 1, Y: 1}, {X: 0, Y: 1, L: 1}}; !sameCoordSet(plan.Moved, want) || len(plan.Passages) != 2 {
		t.Fatalf("fallback moved %+v passages %+v", plan.Moved, plan.Passages)
	}
	if _, wrote, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{}, Dir: "E", Distance: 1, LineFallback: true}); err != nil || !wrote.LineFallback {
		t.Fatalf("fallback write: %+v err %v", wrote, err)
	}
	if _, err := store.PreviewShiftRooms(id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{}, Dir: "N", Distance: 1}); !errors.Is(err, ErrShiftNoPassage) {
		t.Fatalf("no passage err = %v", err)
	}
}

func TestShiftRoomsRefusals(t *testing.T) {
	phrase := "squeeze through"
	cases := []struct {
		name  string
		setup func(t *testing.T, store *Store, id int64)
		in    ShiftRoomsInput
		want  error
		cells []ZoneCoord
	}{
		{name: "empty", in: ShiftRoomsInput{Zone: "Vale", Dir: "E", Distance: 1}, want: ErrShiftEmpty},
		{name: "bad direction", in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "U", Distance: 1}, want: ErrShiftBadDirection},
		{name: "diagonal", in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "NE", Distance: 1}, want: ErrShiftBadDirection},
		{name: "distance", in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 31}, want: ErrShiftDistance},
		{name: "zero distance", in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 0}, want: ErrShiftDistance},
		{name: "missing room", in: ShiftRoomsInput{Zone: "Vale", Rooms: []ZoneCoord{{X: 9, Y: 9}}, Dir: "E", Distance: 1}, want: ErrShiftRoomMissing, cells: []ZoneCoord{{X: 9, Y: 9}}},
		{name: "destination taken", setup: func(t *testing.T, store *Store, id int64) {
			mustWriteOp(t, store, id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Vale", X: 1, Y: 3, Fields: RoomFields{Hint: strPtr("Stray Hut")}})
		}, in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 2}, want: ErrShiftOccupied, cells: []ZoneCoord{{X: 1, Y: 3}}},
		{name: "corridor cell taken", setup: func(t *testing.T, store *Store, id int64) {
			// Fern Hall's passage west to Elm Path is stretched too; its second
			// corridor cell holds a room that does not move (no destination does).
			mustWriteOp(t, store, id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Vale", X: 2, Y: 2, Fields: RoomFields{Hint: strPtr("Stray Hut")}})
		}, in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 2}, want: ErrShiftOccupied, cells: []ZoneCoord{{X: 2, Y: 2}}},
		{name: "sideways passage breaks", in: ShiftRoomsInput{Zone: "Vale", Rooms: []ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}}, Dir: "E", Distance: 1}, want: ErrShiftBreaks, cells: []ZoneCoord{{X: 0, Y: 1}}},
		{name: "passage ahead compressed", in: ShiftRoomsInput{Zone: "Vale", Rooms: []ZoneCoord{{X: 0, Y: 1}, {X: 1, Y: 1}}, Dir: "W", Distance: 2}, want: ErrShiftCompresses, cells: []ZoneCoord{{X: 0, Y: 1}}},
		{name: "traversal phrase", setup: func(t *testing.T, store *Store, id int64) {
			mustWriteOp(t, store, id, TopologyOp{Kind: TopoSetEdgeAttrs, Zone: "Vale", X: 0, Y: 0, Dir: "E", Attrs: EdgeAttrPatch{Phrase: &phrase}})
		}, in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 2}, want: ErrShiftPhrase, cells: []ZoneCoord{{X: 0, Y: 0}}},
		{name: "coordinate range", setup: func(t *testing.T, store *Store, id int64) {
			mustWriteOp(t, store, id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Vale", X: 5, Y: ShiftCoordLimit, Fields: RoomFields{Hint: strPtr("Edge Post")}})
		}, in: ShiftRoomsInput{Zone: "Vale", Rooms: []ZoneCoord{{X: 5, Y: ShiftCoordLimit}}, Dir: "E", Distance: 1}, want: ErrShiftRange, cells: []ZoneCoord{{X: 5, Y: ShiftCoordLimit + 1}}},
		{name: "note on a corridor cell", setup: func(t *testing.T, store *Store, id int64) {
			// A note between Cedar Nook and a staying room belongs to both and
			// stays; the third corridor cell would land on it.
			mustWriteOp(t, store, id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Vale", X: -1, Y: 3, Fields: RoomFields{Hint: strPtr("Lone Hut")}})
			n := "Wet stones."
			if _, err := store.UpsertRoomAnnotation(id, "Vale", 0, 3, 0, AnnotationFields{Note: &n}); err != nil {
				t.Fatal(err)
			}
		}, in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 3}, want: ErrShiftOverlay, cells: []ZoneCoord{{X: 0, Y: 3}}},
		{name: "drawn over a room", setup: func(t *testing.T, store *Store, id int64) {
			mustWriteOp(t, store, id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Vale", X: 9, Y: 9, Fields: RoomFields{Hint: strPtr("Far Shrine")}})
			if err := store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Vale", X: 9, Y: 9, DisplayX: 0, DisplayY: 3}}); err != nil {
				t.Fatal(err)
			}
		}, in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 2}, want: ErrShiftDisplayCollision},
		{name: "stale revision", in: ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 2, ExpectedRevision: int64Ptr(-1)}, want: ErrShiftStaleRevision},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, id := shiftFixture(t)
			if tc.setup != nil {
				tc.setup(t, store, id)
			}
			want := fullState(t, store, id)
			rev := shiftRevision(t, store, id)
			_, _, err := shiftApply(store, id, tc.in)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.cells != nil {
				var ref *ShiftRefusal
				if !errors.As(err, &ref) || !reflect.DeepEqual(ref.Cells, tc.cells) {
					t.Fatalf("refusal = %#v, want cells %+v", err, tc.cells)
				}
			}
			if got := fullState(t, store, id); !reflect.DeepEqual(got, want) {
				t.Fatal("a refused shift wrote something")
			}
			if after := shiftRevision(t, store, id); after != rev {
				t.Fatalf("revision moved %d → %d", rev, after)
			}
		})
	}
}

func TestShiftRoomsPipeRunCap(t *testing.T) {
	store := newMapperTestStore(t)
	rooms := []Room{{Zone: "Z", X: 0, Y: 0, Hint: "Start", EDirs: `["E"]`, Doors: `[]`, Ch: 4}}
	for y := 1; y <= 3; y++ {
		rooms = append(rooms, Room{Zone: "Z", X: 0, Y: y, Pipe: true, Ch: 12, Exits: "EW", EDirs: `[]`, Doors: `[]`})
	}
	rooms = append(rooms, Room{Zone: "Z", X: 0, Y: 4, Hint: "End", EDirs: `["W"]`, Doors: `[]`, Ch: 8})
	id, err := store.CreateMapSet(MapSetInput{Name: "cap", Rooms: rooms})
	if err != nil {
		t.Fatal(err)
	}
	in := ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 0, Y: 4}}, Dir: "E", Distance: ShiftMaxPipeRun - 3}
	if _, err := store.PreviewShiftRooms(id, in); err != nil {
		t.Fatalf("a run of exactly %d cells: %v", ShiftMaxPipeRun, err)
	}
	in.Distance++
	if _, err := store.PreviewShiftRooms(id, in); !errors.Is(err, ErrShiftPipeRun) {
		t.Fatalf("a run of %d cells: err = %v", ShiftMaxPipeRun+1, err)
	}
}

// A refusal's preview still names the set, so the pane can draw it.
func TestShiftRoomsPreviewOfARefusalKeepsTheSet(t *testing.T) {
	store, id := shiftFixture(t)
	plan, err := store.PreviewShiftRooms(id, ShiftRoomsInput{Zone: "Vale", Rooms: []ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}}, Dir: "E", Distance: 1})
	if !errors.Is(err, ErrShiftBreaks) || len(plan.Moved) != 2 {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	ok, err := store.PreviewShiftRooms(id, ShiftRoomsInput{Zone: "Vale", Rooms: farSide(), Dir: "E", Distance: 1})
	if err != nil || len(ok.Moved) != 4 || len(ok.Pipes) != 2 {
		t.Fatalf("plan=%+v err=%v", ok, err)
	}
	sort.Slice(ok.Pipes, func(i, j int) bool { return ok.Pipes[i].X < ok.Pipes[j].X })
	if ok.Pipes[0] != (ZoneCoord{X: 0, Y: 1}) || ok.Pipes[1] != (ZoneCoord{X: 2, Y: 1}) {
		t.Fatalf("pipes = %+v", ok.Pipes)
	}
}

func int64Ptr(v int64) *int64 { return &v }

func shiftRevision(t *testing.T, store *Store, id int64) int64 {
	t.Helper()
	set, err := store.GetMapSet(id)
	if err != nil {
		t.Fatal(err)
	}
	return set.TopologyRevision
}

// dtFixture: Gate (0,0) E→ Hall (0,1); Hall's step S faces the empty cell
// (1,1), a marked death trap with a safety condition; Tower (1,0) stays beside
// it, so the mark stays with Tower (the zone-move rule).
func dtFixture(t *testing.T) (*Store, int64) {
	t.Helper()
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "dt", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Gate", Exits: "E", EDirs: `["E"]`, Doors: `[]`, Ch: 4},
		{Zone: "Z", X: 0, Y: 1, Hint: "Hall", Exits: "W S", EDirs: `["W","S"]`, Doors: `[]`, Ch: 8 | 2},
		{Zone: "Z", X: 1, Y: 0, Hint: "Tower", Exits: "", EDirs: `[]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := store.UpsertRoomAnnotation(id, "Z", 1, 1, 0, AnnotationFields{DT: &yes, DTCond: &DTConditionPatch{Var: "levitate", Value: "1"}}); err != nil {
		t.Fatal(err)
	}
	return store, id
}

func dtMarkAt(t *testing.T, store *Store, id int64, x, y int) *RoomAnnotation {
	t.Helper()
	a, ok, err := store.GetRoomAnnotation(id, "Z", x, y, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return nil
	}
	return &a
}

// A death-trap mark on an empty cell beside both a moved and a staying room is
// copied to the cell the moved room's step now faces, condition included; the
// original stays guarding the staying room, and one undo removes the copy.
func TestShiftRoomsCopiesADeathTrapMarkSoBothSidesStayGuarded(t *testing.T) {
	store, id := dtFixture(t)
	want := fullState(t, store, id)
	before, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 0, Y: 1}}, Dir: "E", Distance: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.DTCopies, []ZoneCoord{{X: 1, Y: 3}}) {
		t.Fatalf("plan copies = %+v", plan.DTCopies)
	}
	for _, c := range [][2]int{{1, 1}, {1, 3}} {
		a := dtMarkAt(t, store, id, c[0], c[1])
		if a == nil || !a.DT || a.DTSafeVar == nil || *a.DTSafeVar != "levitate" || a.DTSafeValue == nil || *a.DTSafeValue != "1" {
			t.Fatalf("mark at %v = %+v", c, a)
		}
	}
	if applied, err := store.RestoreTopologyBeforeAtRevision(id, before, before.Revision+1); err != nil || !applied {
		t.Fatalf("undo %v %v", applied, err)
	}
	if got := fullState(t, store, id); !reflect.DeepEqual(got.Annotations, want.Annotations) || !reflect.DeepEqual(got.Rooms, want.Rooms) {
		t.Fatalf("undo left\n%+v\nwant\n%+v", got.Annotations, want.Annotations)
	}
}

// The mirror case and the diagonals: a mark that goes with the set (it borders
// no staying room on the six sides) leaves a copy behind for a staying room
// whose diagonal step faces it, and a mark that stays gets a copy for a moved
// room whose diagonal step faced it.
func TestShiftRoomsCopiesDeathTrapMarksAcrossDiagonals(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "dt", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Gate", Exits: "E", EDirs: `["E"]`, Doors: `[]`, Ch: 4},
		{Zone: "Z", X: 0, Y: 1, Hint: "Hall", Exits: "W", EDirs: `["W"]`, Doors: `[]`, Ch: 8},
		{Zone: "Z", X: 2, Y: 0, Hint: "Shed", Exits: "", EDirs: `[]`, Doors: `[]`},
		{Zone: "Z", X: -2, Y: 1, Hint: "Loft", Exits: "", EDirs: `[]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	// (1,1): beside Hall only (six sides) → goes with it; Shed's NE step faces it.
	// (-1,0): beside Gate (stays) and diagonal to Hall (SW... NW of Hall) → stays.
	for _, c := range [][2]int{{1, 1}, {-1, 0}} {
		if _, err := store.UpsertRoomAnnotation(id, "Z", c[0], c[1], 0, AnnotationFields{DT: &yes}); err != nil {
			t.Fatal(err)
		}
	}
	_, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 0, Y: 1}, {X: -2, Y: 1}}, Dir: "E", Distance: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.DTCopies, []ZoneCoord{{X: -1, Y: 3}, {X: 1, Y: 1}}) {
		t.Fatalf("plan copies = %+v", plan.DTCopies)
	}
	for _, c := range [][2]int{{1, 4}, {1, 1}, {-1, 0}, {-1, 3}} {
		if a := dtMarkAt(t, store, id, c[0], c[1]); a == nil || !a.DT {
			t.Fatalf("no mark at %v", c)
		}
	}
}

// A copy that lands on a cell carrying a note sets the death-trap fields on
// that row and leaves the note; undo puts the row back exactly.
func TestShiftRoomsCopiesADeathTrapMarkOntoANoteAndUndoKeepsTheNote(t *testing.T) {
	store, id := dtFixture(t)
	n := "Loose gravel."
	if _, err := store.UpsertRoomAnnotation(id, "Z", 1, 3, 0, AnnotationFields{Note: &n}); err != nil {
		t.Fatal(err)
	}
	want := fullState(t, store, id)
	before, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 0, Y: 1}}, Dir: "E", Distance: 2})
	if err != nil || !reflect.DeepEqual(plan.DTCopies, []ZoneCoord{{X: 1, Y: 3}}) {
		t.Fatalf("shift: copies %+v err %v", plan.DTCopies, err)
	}
	if a := dtMarkAt(t, store, id, 1, 3); a == nil || !a.DT || a.Note != n || a.DTSafeVar == nil || *a.DTSafeVar != "levitate" {
		t.Fatalf("row at (1,3) = %+v", a)
	}
	if ok, err := store.RestoreTopologyBeforeAtRevision(id, before, before.Revision+1); err != nil || !ok {
		t.Fatalf("undo %v %v", ok, err)
	}
	if got := fullState(t, store, id); !reflect.DeepEqual(got.Annotations, want.Annotations) {
		t.Fatalf("undo left\n%+v\nwant\n%+v", got.Annotations, want.Annotations)
	}
}

// A note written on an inserted copy after the shift survives the undo: only
// the copy's death-trap fields go.
func TestShiftRoomsUndoKeepsANoteWrittenOnACopy(t *testing.T) {
	store, id := dtFixture(t)
	before, _, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 0, Y: 1}}, Dir: "E", Distance: 2})
	if err != nil {
		t.Fatal(err)
	}
	n := "Spikes under the sand."
	if _, err := store.UpsertRoomAnnotation(id, "Z", 1, 3, 0, AnnotationFields{Note: &n}); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.RestoreTopologyBeforeAtRevision(id, before, before.Revision+1); err != nil || !ok {
		t.Fatalf("undo %v %v", ok, err)
	}
	a := dtMarkAt(t, store, id, 1, 3)
	if a == nil || a.Note != n || a.DT || a.DTSafeVar != nil || a.DTSafeValue != nil {
		t.Fatalf("row at (1,3) after the undo = %+v, want the note without the copied mark", a)
	}
}

// A weaker mark at the copy's cell is raised to the source's strength (a
// condition alone, a conditional trap under an unconditional source), and
// undo restores its exact fields.
func TestShiftRoomsRaisesAWeakerMarkAtTheCopyCell(t *testing.T) {
	for _, tc := range []struct {
		name string
		prev AnnotationFields
	}{
		{"a condition alone", AnnotationFields{DTCond: &DTConditionPatch{Var: "rope", Value: "1"}}},
		{"a conditional trap", AnnotationFields{DT: boolPtr(true), DTCond: &DTConditionPatch{Var: "rope", Value: "1"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newMapperTestStore(t)
			id, err := store.CreateMapSet(MapSetInput{Name: "dt", Rooms: []Room{
				{Zone: "Z", X: 0, Y: 0, Hint: "Gate", Exits: "E", EDirs: `["E"]`, Doors: `[]`, Ch: 4},
				{Zone: "Z", X: 0, Y: 1, Hint: "Hall", Exits: "W S", EDirs: `["W","S"]`, Doors: `[]`, Ch: 8 | 2},
				{Zone: "Z", X: 1, Y: 0, Hint: "Tower", Exits: "", EDirs: `[]`, Doors: `[]`},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.UpsertRoomAnnotation(id, "Z", 1, 1, 0, AnnotationFields{DT: boolPtr(true)}); err != nil {
				t.Fatal(err)
			}
			if _, err := store.UpsertRoomAnnotation(id, "Z", 1, 3, 0, tc.prev); err != nil {
				t.Fatal(err)
			}
			want := fullState(t, store, id)
			before, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 0, Y: 1}}, Dir: "E", Distance: 2})
			if err != nil || !reflect.DeepEqual(plan.DTCopies, []ZoneCoord{{X: 1, Y: 3}}) {
				t.Fatalf("shift: copies %+v err %v", plan.DTCopies, err)
			}
			if a := dtMarkAt(t, store, id, 1, 3); a == nil || !a.DT || a.DTSafeVar != nil || a.DTSafeValue != nil {
				t.Fatalf("mark at (1,3) = %+v, want an unconditional trap", a)
			}
			if ok, err := store.RestoreTopologyBeforeAtRevision(id, before, before.Revision+1); err != nil || !ok {
				t.Fatalf("undo %v %v", ok, err)
			}
			if got := fullState(t, store, id); !reflect.DeepEqual(got.Annotations, want.Annotations) {
				t.Fatalf("undo left\n%+v\nwant\n%+v", got.Annotations, want.Annotations)
			}
		})
	}
}

// A corridor ending in a marked empty cell: the step guard walks Hall's step
// west through the pipe run to the mark. When the run and Hall move, the cell
// past the run's new end gets a copy.
func TestShiftRoomsCopiesTheMarkPastAPipeRunsEnd(t *testing.T) {
	store := newMapperTestStore(t)
	pipe := func(y int) Room {
		return Room{Zone: "Z", X: 0, Y: y, Pipe: true, Ch: 12, Exits: "EW", EDirs: "[]", Doors: "[]"}
	}
	id, err := store.CreateMapSet(MapSetInput{Name: "dt", Rooms: []Room{
		pipe(1), pipe(2),
		{Zone: "Z", X: 0, Y: 3, Hint: "Hall", Exits: "W", EDirs: `["W"]`, Doors: `[]`, Ch: 8},
		{Zone: "Z", X: 1, Y: 0, Hint: "Tower", Exits: "S", EDirs: `["S"]`, Doors: `[]`, Ch: 2},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertRoomAnnotation(id, "Z", 0, 0, 0, AnnotationFields{DT: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	_, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{Y: 1}, {Y: 2}, {Y: 3}}, Dir: "E", Distance: 2})
	if err != nil || !reflect.DeepEqual(plan.DTCopies, []ZoneCoord{{Y: 2}}) {
		t.Fatalf("shift: copies %+v err %v", plan.DTCopies, err)
	}
}

// A passage recorded by OBS is an exact corridor. Once stretched, the corridor
// runs over pipe cells to the far room; stretching it again from either end is
// no loop, and the far room and the corridor cells move together.
func TestShiftRoomsStretchesAnExactCorridorAgainFromBothEnds(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "c", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Garnet", EDirs: `["E"]`, Doors: `[]`, Ch: 4},
		{Zone: "Z", X: 0, Y: 1, Hint: "Hazel", EDirs: `["W"]`, Doors: `[]`, Ch: 8},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		from, to EdgeCell
		dir, cmd string
	}{{EdgeCell{Zone: "Z"}, EdgeCell{Zone: "Z", Y: 1}, "E", "e"}, {EdgeCell{Zone: "Z", Y: 1}, EdgeCell{Zone: "Z"}, "W", "w"}} {
		corridor := MapEdge{MapSetID: id, Kind: EdgeKindCorridor, Source: EdgeSourceAutorecord, Passable: true,
			FromZone: "Z", FromX: c.from.X, FromY: c.from.Y, Dir: c.dir, Command: c.cmd, EdgeAttrs: EdgeAttrs{Weight: 1}}
		to := c.to
		corridor.SetTo(&to)
		if err := store.DB().Where("map_set_id=? AND from_x=? AND from_y=? AND dir=?", id, c.from.X, c.from.Y, c.dir).Delete(&MapEdge{}).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.DB().Create(&corridor).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{}, Dir: "E", Distance: 2}); err != nil {
		t.Fatalf("first stretch: %v", err)
	}
	plan, err := store.PreviewShiftRooms(id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{}, Dir: "E", Distance: 2})
	if err != nil || !reflect.DeepEqual(plan.Moved, []ZoneCoord{{Y: 1}, {Y: 2}, {Y: 3}}) {
		t.Fatalf("second stretch from Garnet: moved %+v, err %v", plan.Moved, err)
	}
	plan, err = store.PreviewShiftRooms(id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{Y: 3}, Dir: "W", Distance: 1})
	if err != nil || !reflect.DeepEqual(plan.Moved, []ZoneCoord{{}, {Y: 1}, {Y: 2}}) {
		t.Fatalf("stretch from Hazel west: moved %+v, err %v", plan.Moved, err)
	}
}

// Gate (0,0) E→ Hall (0,1). Tower's exit N and Watch's exit N lead nowhere
// on the map (dangling rows). A stretch that puts a corridor cell or the moved
// room in front of such an exit would let the derivation wire a passage the
// game does not have: refused, both cells named. A wall on the face holds.
func TestShiftRoomsRefusesToWireAnExitThatLedNowhere(t *testing.T) {
	fixture := func(t *testing.T, extra Room) (*Store, int64) {
		store := newMapperTestStore(t)
		id, err := store.CreateMapSet(MapSetInput{Name: "c", Rooms: []Room{
			{Zone: "Z", X: 0, Y: 0, Hint: "Gate", EDirs: `["E"]`, Doors: `[]`, Ch: 4},
			{Zone: "Z", X: 0, Y: 1, Hint: "Hall", EDirs: `["W"]`, Doors: `[]`, Ch: 8},
			extra,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return store, id
	}
	shiftHall := ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 0, Y: 1}}, Dir: "E", Distance: 2}
	for _, tc := range []struct {
		name  string
		extra Room
		cells []ZoneCoord
	}{
		{"a corridor cell before an exit", Room{Zone: "Z", X: 1, Y: 2, Hint: "Tower", EDirs: `["N"]`, Doors: `[]`, Ch: 1}, []ZoneCoord{{X: 0, Y: 2}, {X: 1, Y: 2}}},
		{"the moved room before an exit", Room{Zone: "Z", X: 1, Y: 3, Hint: "Watch", EDirs: `["N"]`, Doors: `[]`, Ch: 1}, []ZoneCoord{{X: 0, Y: 3}, {X: 1, Y: 3}}},
		{"a diagonal exit", Room{Zone: "Z", X: 1, Y: 4, Hint: "Spire", EDirs: `["NW"]`, Doors: `[]`}, []ZoneCoord{{X: 0, Y: 3}, {X: 1, Y: 4}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, id := fixture(t, tc.extra)
			want := fullState(t, store, id)
			_, _, err := shiftApply(store, id, shiftHall)
			var ref *ShiftRefusal
			if !errors.Is(err, ErrShiftNewPassage) || !errors.As(err, &ref) || !reflect.DeepEqual(ref.Cells, tc.cells) {
				t.Fatalf("err = %v", err)
			}
			if got := fullState(t, store, id); !reflect.DeepEqual(got, want) {
				t.Fatal("a refused shift wrote")
			}
		})
	}
	t.Run("a wall holds the face", func(t *testing.T) {
		store, id := fixture(t, Room{Zone: "Z", X: 1, Y: 2, Hint: "Tower", EDirs: `["N"]`, Doors: `[]`, Ch: 1})
		// A hand-drawn wall over Tower's face N (what «нет прохода» writes).
		db := store.DB()
		if err := db.Where("map_set_id=? AND from_x=1 AND from_y=2 AND dir='N'", id).Delete(&MapEdge{}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&MapEdge{MapSetID: id, Kind: EdgeKindGrid, Source: EdgeSourceManual, FromZone: "Z", FromX: 1, FromY: 2, Dir: "N", EdgeAttrs: EdgeAttrs{Weight: 1}}).Error; err != nil {
			t.Fatal(err)
		}
		if _, _, err := shiftApply(store, id, shiftHall); err != nil {
			t.Fatalf("shift past a walled exit: %v", err)
		}
	})
}

func sameCoordSet(a, b []ZoneCoord) bool {
	if len(a) != len(b) {
		return false
	}
	in := map[ZoneCoord]int{}
	for _, c := range a {
		in[c]++
	}
	for _, c := range b {
		if in[c] == 0 {
			return false
		}
		in[c]--
	}
	return true
}

// The fallback set is judged by the same rules: a diagonal passage across the
// line would break, so the loop's fallback is refused, and the plan says it
// was the fallback that was judged.
func TestShiftRoomsLineFallbackIsJudgedByTheSameRules(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "loop", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Near", EDirs: `["E","S"]`, Doors: `[]`, Ch: 4 | 2},
		{Zone: "Z", X: 0, Y: 1, Hint: "Far", EDirs: `["W","S"]`, Doors: `[]`, Ch: 8 | 2},
		{Zone: "Z", X: 1, Y: 0, Hint: "Yard", EDirs: `["N","E"]`, Doors: `[]`, Ch: 1 | 4},
		{Zone: "Z", X: 1, Y: 1, Hint: "Shed", EDirs: `["N","W"]`, Doors: `[]`, Ch: 1 | 8},
		{Zone: "Z", X: 2, Y: 0, Hint: "Well", EDirs: `["NE"]`, Doors: `[]`},
		{Zone: "Z", X: 1, Y: 2, Hint: "Byre", EDirs: `["SW"]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustWriteOp(t, store, id, TopologyOp{Kind: TopoLink, Zone: "Z", X: 2, Y: 0, Dir: "NE"})
	plan, err := store.PreviewShiftRooms(id, ShiftRoomsInput{Zone: "Z", From: &ZoneCoord{}, Dir: "E", Distance: 1})
	if !errors.Is(err, ErrShiftBreaks) || !plan.LineFallback {
		t.Fatalf("fallback over a diagonal: line_fallback %v err %v", plan.LineFallback, err)
	}
}

// The slim rooms carry the row id, and a shift keeps it: the UI tells a
// moved room from one that came to its cell by it.
func TestShiftRoomsKeepsTheSlimRoomID(t *testing.T) {
	store, id := dtFixture(t)
	before, err := store.ListSlimRooms(id, "Z")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, r := range before {
		if r.ID == 0 {
			t.Fatalf("slim room %q has no id", r.H)
		}
		ids[r.H] = r.ID
	}
	if _, _, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 0, Y: 1}}, Dir: "E", Distance: 2}); err != nil {
		t.Fatal(err)
	}
	after, err := store.ListSlimRooms(id, "Z")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range after {
		if !r.P && r.ID != ids[r.H] {
			t.Fatalf("%q: id %d after the shift, %d before", r.H, r.ID, ids[r.H])
		}
	}
}

// A mark beside a moving pipe that no room's step runs through toward it gets
// no copy: no step of the moved side ends there.
func TestShiftRoomsCopiesNoMarkBesideAPipeRunsSide(t *testing.T) {
	store := newMapperTestStore(t)
	pipe := func(y int) Room {
		return Room{Zone: "Z", X: 0, Y: y, Pipe: true, Ch: 12, Exits: "EW", EDirs: "[]", Doors: "[]"}
	}
	id, err := store.CreateMapSet(MapSetInput{Name: "dt", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, Hint: "Gate", Exits: "E", EDirs: `["E"]`, Doors: `[]`, Ch: 4},
		pipe(1), pipe(2),
		{Zone: "Z", X: 0, Y: 3, Hint: "Hall", Exits: "W", EDirs: `["W"]`, Doors: `[]`, Ch: 8},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// (1,1): the moving pipe (0,2) is its north-east neighbour, with no room
	// behind it on that diagonal; Gate's step south-east faces it but stays.
	if _, err := store.UpsertRoomAnnotation(id, "Z", 1, 1, 0, AnnotationFields{DT: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	_, plan, err := shiftApply(store, id, ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{Y: 2}, {Y: 3}}, Dir: "E", Distance: 2})
	if err != nil || len(plan.DTCopies) != 0 {
		t.Fatalf("shift: copies %+v err %v", plan.DTCopies, err)
	}
}

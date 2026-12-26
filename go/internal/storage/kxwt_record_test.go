package storage

import (
	"strings"
	"testing"
)

// Synthetic areas, names and numbers with the real kxwt shape: north is y+1,
// east is x+1, coordinates are global and large.
type kxwtStep struct {
	vnum, area int64
	areaName   string
	x, y, z    int
	plane      int
	size       int // xsize = ysize; 0 means 1
	hint, desc string
	exits      string
	fromVnum   int64
	dir, cmd   string
}

func kxwtRecord(t *testing.T, store *Store, setID int64, st kxwtStep) (KxwtRecordResult, TopologyBefore) {
	t.Helper()
	hint, desc, exits := st.hint, st.desc, st.exits
	size := st.size
	if size == 0 {
		size = 1
	}
	var res KxwtRecordResult
	before, found, err := store.ApplyTopologyOp(setID, TopologyOp{Kind: TopoKxwtRecord, Kxwt: &KxwtRecordInput{
		Vnum: st.vnum, Area: st.area, AreaName: st.areaName, X: st.x, Y: st.y, Z: st.z, Plane: st.plane, HasPos: true,
		XSize: size, YSize: size,
		Fields:   RoomFields{Hint: &hint, Desc: &desc, Exits: &exits},
		FromVnum: st.fromVnum, Dir: st.dir, Command: st.cmd,
		RecordBatchID: "kx-test", RecordOrigin: "session:1", Result: &res,
	}})
	if err != nil || !found {
		t.Fatalf("record %d: found=%v err=%v", st.vnum, found, err)
	}
	return res, before
}

func edgeBetween(t *testing.T, store *Store, setID int64, from, to EdgeCell, kind string) *MapEdge {
	t.Helper()
	edges, err := store.ListMapEdges(setID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range edges {
		e := edges[i]
		if e.Kind != kind || e.FromZone != from.Zone || e.FromX != from.X || e.FromY != from.Y || e.FromL != from.L {
			continue
		}
		if e.ToZone != nil && *e.ToZone == to.Zone && *e.ToX == to.X && *e.ToY == to.Y && *e.ToL == to.L {
			return &e
		}
	}
	return nil
}

func TestKxwtRecordPlacesByCoordinatesKeysZonesByAreaAndLinks(t *testing.T) {
	store := newMapperTestStore(t)
	setID, err := store.CreateEmptyMapSet("aa")
	if err != nil {
		t.Fatal(err)
	}
	const landing = "You are near the ferry landing."
	// First room of an empty set: a zone named after the area (no trailing
	// period), at the origin.
	res, _ := kxwtRecord(t, store, setID, kxwtStep{vnum: 71002, area: 7100, areaName: landing, x: -3100, y: 41,
		hint: "A tarred jetty", desc: "Planks creak over grey water.", exits: "north east"})
	zone := "You are near the ferry landing"
	if !res.Created || res.Cell != (EdgeCell{zone, 0, 0, 0}) || res.Placement != "coords" {
		t.Fatalf("first room: %+v", res)
	}
	r := roomAt(t, store, setID, zone, 0, 0, 0)
	if r == nil || r.Vnum == nil || *r.Vnum != 71002 || *r.KxArea != 7100 || *r.KxX != -3100 || *r.KxY != 41 || r.RecordSource != EdgeSourceAutorecord {
		t.Fatalf("stored room: %+v", r)
	}

	// North: y+1 in the game is x−1 on the grid.
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 71001, area: 7100, areaName: landing, x: -3100, y: 42,
		hint: "A rope walk", desc: "Coils of rope lie in the sun.", exits: "east south", fromVnum: 71002, dir: "N"})
	if res.Cell != (EdgeCell{zone, -1, 0, 0}) || res.Placement != "coords" || res.Edge != "corridor" {
		t.Fatalf("north room: %+v", res)
	}
	// East of that: x+1 in the game is y+1 on the grid.
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 71003, area: 7100, areaName: landing, x: -3099, y: 42,
		hint: "A net loft", desc: "Nets hang drying from the rafters.", exits: "west", fromVnum: 71001, dir: "E"})
	if res.Cell != (EdgeCell{zone, -1, 1, 0}) {
		t.Fatalf("east room: %+v", res)
	}
	a, b := EdgeCell{zone, -1, 0, 0}, EdgeCell{zone, -1, 1, 0}
	if e := edgeBetween(t, store, setID, a, b, EdgeKindCorridor); e == nil || e.Dir != "E" {
		t.Fatalf("no corridor east: %+v", e)
	}
	if e := edgeBetween(t, store, setID, b, a, EdgeKindCorridor); e == nil || e.Dir != "W" {
		t.Fatalf("no corridor back west: %+v", e)
	}

	// Revisit by vnum: nothing to write, whatever the text says now.
	before, found, err := store.ApplyTopologyOp(setID, TopologyOp{Kind: TopoKxwtRecord, Kxwt: &KxwtRecordInput{
		Vnum: 71003, Area: 7100, X: -3099, Y: 42, HasPos: true, FromVnum: 71001, Dir: "E"}})
	if err != nil || !found || !before.NoOp {
		t.Fatalf("revisit: found=%v noop=%v err=%v", found, before.NoOp, err)
	}

	// A portal into a new area: a new zone, the first room at its origin, a
	// portal with the command typed.
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 72010, area: 7200, areaName: "The Hollow Oak", x: 900, y: -40, z: 0,
		hint: "Inside a hollow oak", desc: "Light filters through knotholes.", exits: "down", fromVnum: 71003, cmd: "enter oak"})
	if res.Cell != (EdgeCell{"The Hollow Oak", 0, 0, 0}) || res.Edge != "portal" {
		t.Fatalf("portal room: %+v", res)
	}
	if e := edgeBetween(t, store, setID, b, res.Cell, EdgeKindSeam); e == nil || e.Command != "enter oak" {
		t.Fatalf("no portal: %+v", e)
	}

	// The user renames the zone; the area's next room still goes there.
	if _, _, err := store.ApplyTopologyOp(setID, TopologyOp{Kind: TopoMoveRooms, ZoneMove: &ZoneMoveInput{SourceZone: zone, TargetZone: "Ferry", AllSource: true, ExpectedRevision: mustRevision(t, store, setID)}}); err != nil {
		t.Fatal(err)
	}
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 71004, area: 7100, areaName: landing, x: -3100, y: 40,
		hint: "A toll booth", desc: "A shuttered window faces the road.", exits: "north", fromVnum: 71002, dir: "S"})
	if res.Cell != (EdgeCell{"Ferry", 1, 0, 0}) || res.Placement != "coords" {
		t.Fatalf("after rename: %+v", res)
	}
}

func mustRevision(t *testing.T, store *Store, setID int64) int64 {
	t.Helper()
	set, err := store.GetMapSet(setID)
	if err != nil {
		t.Fatal(err)
	}
	return set.TopologyRevision
}

// Coordinates that point at a taken cell, and a negative plane, fall back to
// a step from the room the player came from, and say so.
func TestKxwtRecordFallsBackToTheStep(t *testing.T) {
	store := newMapperTestStore(t)
	setID, _ := store.CreateEmptyMapSet("aa")
	kxwtRecord(t, store, setID, kxwtStep{vnum: 10, area: 1, areaName: "Maze", x: 0, y: 0, hint: "Maze", desc: "Twisty.", exits: "north east"})
	// A room whose coordinates collide with the first (the server stacks
	// "inside" rooms on one spot).
	res, _ := kxwtRecord(t, store, setID, kxwtStep{vnum: 11, area: 1, areaName: "Maze", x: 0, y: 0, hint: "Maze nook", desc: "Twistier.", exits: "west", fromVnum: 10, dir: "E"})
	if res.Cell != (EdgeCell{"Maze", 0, 1, 0}) || res.Placement != "step" || !strings.Contains(res.Note, "another room holds") {
		t.Fatalf("overlap: %+v", res)
	}
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 12, area: 1, areaName: "Maze", x: 50, y: 50, plane: -1, hint: "Shifting hall", desc: "The walls move.", exits: "south", fromVnum: 10, dir: "N"})
	if res.Cell != (EdgeCell{"Maze", -1, 0, 0}) || res.Placement != "step" || !strings.Contains(res.Note, "negative plane") {
		t.Fatalf("negative plane: %+v", res)
	}
}

// A step into a new room that prints no way back (a chute) records no
// reverse corridor: the recorded passage is the step alone. (The grid face
// back that derivation makes from the top room's own exits line is another
// matter and is unchanged.)
func TestKxwtRecordNewRoomWithoutTheWayBackGetsNoReverseCorridor(t *testing.T) {
	store := newMapperTestStore(t)
	setID, _ := store.CreateEmptyMapSet("aa")
	kxwtRecord(t, store, setID, kxwtStep{vnum: 20, area: 2, areaName: "Chute", x: 0, y: 0, hint: "Chute top", desc: "A slick slope.", exits: "east"})
	res, _ := kxwtRecord(t, store, setID, kxwtStep{vnum: 21, area: 2, areaName: "Chute", x: 1, y: 0, hint: "Chute bottom", desc: "Mud everywhere.", exits: "north", fromVnum: 20, dir: "E"})
	top, bottom := EdgeCell{"Chute", 0, 0, 0}, EdgeCell{"Chute", 0, 1, 0}
	if !res.Created || res.Cell != bottom || res.Edge != "corridor" {
		t.Fatalf("step: %+v", res)
	}
	if e := edgeBetween(t, store, setID, top, bottom, EdgeKindCorridor); e == nil || e.Dir != "E" {
		t.Fatalf("no corridor east: %+v", e)
	}
	if e := edgeBetween(t, store, setID, bottom, top, EdgeKindCorridor); e != nil {
		t.Fatalf("a reverse corridor the new room never printed: %+v", e)
	}
}

// A room recorded from text before kxwt was on gets the vnum instead of a
// twin; undo takes a created room and its passages away again.
func TestKxwtRecordAdoptsATextRoomAndUndoes(t *testing.T) {
	store := newMapperTestStore(t)
	setID, err := store.CreateMapSet(MapSetInput{Name: "aa", Rooms: []Room{{Zone: "Town", X: 0, Y: 0, Hint: "Square", Desc: "A fountain.", Exits: "north", EDirs: `["N"]`, Doors: `[]`}}})
	if err != nil {
		t.Fatal(err)
	}
	var res KxwtRecordResult
	if _, _, err := store.ApplyTopologyOp(setID, TopologyOp{Kind: TopoKxwtRecord, Kxwt: &KxwtRecordInput{
		Vnum: 500, Area: 5, AreaName: "Town", X: 7, Y: 7, HasPos: true, Adopt: &EdgeCell{"Town", 0, 0, 0}, Result: &res}}); err != nil {
		t.Fatal(err)
	}
	if !res.Adopted || res.Created {
		t.Fatalf("adopt: %+v", res)
	}
	if r := roomAt(t, store, setID, "Town", 0, 0, 0); r.Vnum == nil || *r.Vnum != 500 || *r.KxX != 7 {
		t.Fatalf("adopted room: %+v", r)
	}
	res, before := kxwtRecord(t, store, setID, kxwtStep{vnum: 501, area: 5, areaName: "Town", x: 7, y: 8, hint: "Gate", desc: "An iron gate.", exits: "south", fromVnum: 500, dir: "N"})
	if res.Cell != (EdgeCell{"Town", -1, 0, 0}) || res.Placement != "coords" {
		t.Fatalf("north of adopted: %+v", res)
	}
	if _, err := store.RestoreTopologyBefore(setID, before); err != nil {
		t.Fatal(err)
	}
	if roomAt(t, store, setID, "Town", -1, 0, 0) != nil {
		t.Fatal("undo left the created room")
	}
	if e := edgeBetween(t, store, setID, EdgeCell{"Town", 0, 0, 0}, EdgeCell{"Town", -1, 0, 0}, EdgeKindCorridor); e != nil {
		t.Fatalf("undo left the corridor: %+v", e)
	}
}

// A level taken from the server's z stays within kxwtMaxLevel of the map's
// origin, also relative to a room of the zone.
func TestKxwtRecordClampsTheLevel(t *testing.T) {
	store := newMapperTestStore(t)
	setID, _ := store.CreateEmptyMapSet("aa")
	kxwtRecord(t, store, setID, kxwtStep{vnum: 1, area: 1, areaName: "Tower", x: 0, y: 0, z: 0, hint: "Base", desc: "A base.", exits: "up"})
	res, _ := kxwtRecord(t, store, setID, kxwtStep{vnum: 2, area: 1, areaName: "Tower", x: 0, y: 0, z: 5000, hint: "Spire", desc: "A spire.", exits: "down", fromVnum: 1, dir: "U"})
	if res.Cell.L != kxwtMaxLevel {
		t.Fatalf("level %d, want %d", res.Cell.L, kxwtMaxLevel)
	}
}

// Rooms of a larger tile (xsize×ysize 8×8 in open country) report the corner
// of their tile on the fine global grid: neighbours differ by the size, and
// one step is one cell. Synthetic numbers with the real shape.
func TestKxwtRecordStepsInUnitsOfTheRoomSize(t *testing.T) {
	store := newMapperTestStore(t)
	setID, _ := store.CreateEmptyMapSet("aa")
	village := "Village"
	fields := "Open fields"
	// A 1×1 village street, then east over the edge into 8×8 fields.
	kxwtRecord(t, store, setID, kxwtStep{vnum: 100, area: 10, areaName: village, x: -3001, y: 21, hint: "A lane end", desc: "The lane ends at a stile.", exits: "east"})
	res, _ := kxwtRecord(t, store, setID, kxwtStep{vnum: 200, area: 20, areaName: fields, x: -3000, y: 16, size: 8, hint: "Stubble field", desc: "Cut stalks crunch underfoot.", exits: "east west north", fromVnum: 100, dir: "E"})
	if res.Cell != (EdgeCell{fields, 0, 0, 0}) || res.Placement != "coords" {
		t.Fatalf("first field: %+v", res)
	}
	// Straight east: one cell per room, not eight.
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 201, area: 20, areaName: fields, x: -2992, y: 16, size: 8, hint: "Barley field", desc: "Barley sways.", exits: "east west north", fromVnum: 200, dir: "E"})
	if res.Cell != (EdgeCell{fields, 0, 1, 0}) || res.Placement != "coords" {
		t.Fatalf("east: %+v", res)
	}
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 202, area: 20, areaName: fields, x: -2984, y: 16, size: 8, hint: "Fallow field", desc: "Weeds grow tall.", exits: "west north", fromVnum: 201, dir: "E"})
	if res.Cell != (EdgeCell{fields, 0, 2, 0}) {
		t.Fatalf("east again: %+v", res)
	}
	// A 2×2 block and a loop back: north, west, then south closes on 201.
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 203, area: 20, areaName: fields, x: -2984, y: 24, size: 8, hint: "Hay meadow", desc: "Hay stands in ricks.", exits: "south west", fromVnum: 202, dir: "N"})
	if res.Cell != (EdgeCell{fields, -1, 2, 0}) {
		t.Fatalf("north: %+v", res)
	}
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 204, area: 20, areaName: fields, x: -2992, y: 24, size: 8, hint: "Clover meadow", desc: "Bees drone in clover.", exits: "east south", fromVnum: 203, dir: "W"})
	if res.Cell != (EdgeCell{fields, -1, 1, 0}) || res.Placement != "coords" {
		t.Fatalf("west: %+v", res)
	}
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 201, area: 20, areaName: fields, x: -2992, y: 16, size: 8, fromVnum: 204, dir: "S"})
	if res.Created || res.Cell != (EdgeCell{fields, 0, 1, 0}) || res.Edge != "corridor" {
		t.Fatalf("loop back: %+v", res)
	}
	r := roomAt(t, store, setID, fields, -1, 1, 0)
	if r.KxXSize == nil || *r.KxXSize != 8 || r.KxYSize == nil || *r.KxYSize != 8 {
		t.Fatalf("stored size: %+v", r)
	}
}

// A room of another size than the zone's rooms, or one whose position is
// not a whole number of steps away, is placed by the step, with a note.
func TestKxwtRecordMixedSizesFallBackToTheStep(t *testing.T) {
	store := newMapperTestStore(t)
	setID, _ := store.CreateEmptyMapSet("aa")
	kxwtRecord(t, store, setID, kxwtStep{vnum: 1, area: 1, areaName: "Moor", x: 0, y: 0, size: 8, hint: "Moor", desc: "Heather.", exits: "east north"})
	res, _ := kxwtRecord(t, store, setID, kxwtStep{vnum: 2, area: 1, areaName: "Moor", x: 8, y: 3, hint: "A cairn", desc: "Stones piled high.", exits: "west", fromVnum: 1, dir: "E"})
	if res.Cell != (EdgeCell{"Moor", 0, 1, 0}) || res.Placement != "step" || !strings.Contains(res.Note, "size") {
		t.Fatalf("1x1 among 8x8: %+v", res)
	}
	res, _ = kxwtRecord(t, store, setID, kxwtStep{vnum: 3, area: 1, areaName: "Moor", x: 0, y: 12, size: 8, hint: "Bog", desc: "Black water.", exits: "south", fromVnum: 1, dir: "N"})
	if res.Cell != (EdgeCell{"Moor", -1, 0, 0}) || res.Placement != "step" || !strings.Contains(res.Note, "whole") {
		t.Fatalf("half a step off: %+v", res)
	}
}

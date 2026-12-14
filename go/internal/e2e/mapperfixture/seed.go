// Package mapperfixture creates an isolated five-room mapper database for the
// live reconciliation E2E. It is test infrastructure, not a production seed.
package mapperfixture

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"rubymud/go/internal/e2e/fiveroom"
	"rubymud/go/internal/e2e/walkfixture"
	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/storage"
)

const Zone = "Five Room Loop"

type Options struct {
	RunDir       string
	DBPath       string
	MUDHost      string
	MUDPort      int
	Autorecord   bool
	OneWayRavine bool
	DynamicCrate bool
	HiddenHatch  bool
	// DoorCorridor seeds only the door world's anchor room; OBS records the room
	// behind the door.
	DoorCorridor bool
	// DeathTrap seeds only the death-trap world's yard; OBS records the ledge,
	// and the deadly cell north of it is never on the map.
	DeathTrap bool
	// DeathTrapTarget (with DeathTrap) also seeds the ledge and the target beyond
	// the deadly cell, and marks that empty cell a death trap: the only known way
	// to the target goes through it until OBS records the detour.
	DeathTrapTarget bool
	// NoFly (with DeathTrap) seeds the yard open to the west and the whole
	// no-fly chasm: its edge, the no-fly cell, the far ledge and the way round.
	// Nothing is marked.
	NoFly bool
	// NoMapSet seeds the session without any map set and writes the synthetic
	// ImportArchiveName ZIP into the run directory for the import E2E.
	NoMapSet bool
	// MapDebts seeds the five-room loop plus what the blocked-corridor,
	// screen-position and screen-overlap E2E need: an exact corridor Room 1 →E
	// Room 2, a map-only leaf (Loop Annex) with its own screen position, and a
	// legacy overlap (Loop Outpost drawn on Room 4's cell) written the way older
	// data could hold it.
	MapDebts bool
	// WalkFixture is an anonymized walk (e2e/fixtures/walks/*.json): only its
	// start room is seeded, at 0/0/0 of the fixture's zone, and OBS records the
	// rest while the walk is replayed.
	WalkFixture string
	// WalkEmpty seeds an empty editable map set instead (the from-scratch
	// demo): the walk's first room is recorded by the player.
	WalkEmpty bool
	// Brief seeds the whole brief-mode gallery (fiveroom brief.go) with full
	// descriptions, as a map recorded in full mode holds it.
	Brief bool
}

// Map-only rooms of the MapDebts fixture. The fake MUD never leads there.
var (
	AnnexCell   = storage.EdgeCell{Zone: Zone, X: -1, Y: 0, L: 0}
	AnnexScreen = storage.EdgeCell{Zone: Zone, X: -1, Y: -1, L: 0}
	OutpostCell = storage.EdgeCell{Zone: Zone, X: -3, Y: 3, L: 0}
)

type Result struct {
	SessionID int64                    `json:"session_id"`
	MapSetID  int64                    `json:"map_set_id"`
	Rooms     map[int]storage.EdgeCell `json:"rooms"`
	// ImportArchive is the absolute path of the synthetic ZIP (NoMapSet only).
	ImportArchive string `json:"import_archive,omitempty"`
}

func Seed(opts Options) (Result, error) {
	runDir, err := filepath.Abs(opts.RunDir)
	if err != nil {
		return Result{}, fmt.Errorf("resolve run directory: %w", err)
	}
	dbPath, err := filepath.Abs(opts.DBPath)
	if err != nil {
		return Result{}, fmt.Errorf("resolve database path: %w", err)
	}
	rel, err := filepath.Rel(runDir, dbPath)
	if err != nil || rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return Result{}, fmt.Errorf("database must be a file inside the E2E run directory")
	}
	if opts.MUDHost != "127.0.0.1" && opts.MUDHost != "localhost" {
		return Result{}, fmt.Errorf("test MUD must use loopback")
	}
	if opts.MUDPort <= 0 || opts.MUDPort > 65535 {
		return Result{}, fmt.Errorf("invalid test MUD port")
	}
	if _, err := os.Stat(dbPath); err == nil {
		return Result{}, fmt.Errorf("database already exists: refusing to reuse E2E state")
	} else if !os.IsNotExist(err) {
		return Result{}, fmt.Errorf("inspect database path: %w", err)
	}
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return Result{}, fmt.Errorf("create run directory: %w", err)
	}

	store, err := storage.Open(dbPath)
	if err != nil {
		return Result{}, fmt.Errorf("open isolated storage: %w", err)
	}
	defer store.Close()

	session, err := store.EnsureDefaultSession(opts.MUDHost, opts.MUDPort)
	if err != nil {
		return Result{}, fmt.Errorf("create default session: %w", err)
	}
	session.MCCPEnabled = 0
	if err := store.UpdateSession(session); err != nil {
		return Result{}, fmt.Errorf("disable MCCP for fixture: %w", err)
	}

	if opts.NoMapSet {
		archive := filepath.Join(runDir, ImportArchiveName)
		if err := os.WriteFile(archive, syntheticImportArchive(), 0o600); err != nil {
			return Result{}, fmt.Errorf("write synthetic import archive: %w", err)
		}
		return Result{SessionID: session.ID, Rooms: map[int]storage.EdgeCell{}, ImportArchive: archive}, nil
	}

	allRooms := fiveRooms()
	rooms := allRooms
	archive := "e2e-five-room-loop"
	var walk *walkfixture.Fixture
	if opts.WalkFixture != "" {
		walk, err = walkfixture.LoadFixture(opts.WalkFixture)
		if err != nil {
			return Result{}, err
		}
		start, _ := walk.RoomByID(walk.Start)
		dirs, doors := mapimport.NormExits(start.Exits)
		tag := 1
		rooms = []storage.Room{{
			Zone: walk.Zone, Tag: &tag, Hint: start.Hint, Desc: strings.Join(start.Desc, " "), Exits: start.Exits,
			EDirs: mustJSONStrings(dirs), Doors: mustJSONStrings(doors),
		}}
		archive = "e2e-walk-" + walk.Name
		if opts.WalkEmpty {
			rooms = nil
		}
	} else if opts.Brief {
		rooms = briefRooms()
		archive = "e2e-brief-gallery"
	} else if opts.OneWayRavine {
		rooms = ravineRooms()
		archive = "e2e-ravine-one-way"
	} else if opts.DynamicCrate {
		rooms = crateRooms()
		archive = "e2e-crate-dynamic"
	} else if opts.HiddenHatch {
		rooms = hatchRooms()
		archive = "e2e-hidden-delayed-hatch"
	} else if opts.DoorCorridor {
		rooms = doorRooms()
		archive = "e2e-door-corridor-unseeded-target"
	} else if opts.DeathTrap {
		rooms = []storage.Room{roomInZone(fiveroom.DeathTrapZone, 1, 0, 0, fiveroom.DeathTrapYardHint, fiveroom.DeathTrapYardDesc, fiveroom.DeathTrapYardExits, []string{"N", "E"}, (1<<0)|(1<<2))}
		archive = "e2e-death-trap-unseeded-ledge"
		if opts.NoFly {
			const n, s, e, w = 1 << 0, 1 << 1, 1 << 2, 1 << 3
			room := func(id, x, y int, edirs []string, ch int) storage.Room {
				r, _ := fiveroom.RoomByIDInDeathTrapWorld(id)
				return roomInZone(fiveroom.DeathTrapZone, id, x, y, r.Hint, r.Desc, r.Exits, edirs, ch)
			}
			rooms = []storage.Room{
				roomInZone(fiveroom.DeathTrapZone, 1, 0, 0, fiveroom.DeathTrapYardHint, fiveroom.DeathTrapYardDesc, fiveroom.NoFlyYardExits, []string{"N", "E", "W"}, n|e|w),
				room(30, 0, -1, []string{"E", "W", "S"}, e|w|s),
				room(31, 0, -2, []string{"E", "W"}, e|w),
				room(32, 0, -3, []string{"E", "S"}, e|s),
				room(33, 1, -1, []string{"N", "W"}, n|w),
				room(34, 1, -2, []string{"E", "W"}, e|w),
				room(35, 1, -3, []string{"E", "N"}, e|n),
			}
			archive = "e2e-death-trap-no-fly-chasm"
		}
		if opts.DeathTrapTarget {
			rooms = append(rooms,
				roomInZone(fiveroom.DeathTrapZone, 2, -1, 0, fiveroom.DeathTrapLedgeHint, fiveroom.DeathTrapLedgeDesc, "N S", []string{"N", "S"}, (1<<0)|(1<<1)),
				roomInZone(fiveroom.DeathTrapZone, 4, -3, 0, fiveroom.DeathTrapTargetHint, fiveroom.DeathTrapTargetDesc, fiveroom.DeathTrapTargetExits, []string{"N", "S"}, (1<<0)|(1<<1)),
			)
			archive = "e2e-death-trap-target-beyond-trap"
		}
	} else if opts.MapDebts {
		rooms = append(append([]storage.Room(nil), allRooms...),
			roomAt(Zone, 6, AnnexCell.X, AnnexCell.Y, AnnexCell.L, "Loop Annex", "A cramped annex stores spare compass needles.", "S", []string{"S"}, 1<<1),
			roomAt(Zone, 7, OutpostCell.X, OutpostCell.Y, OutpostCell.L, "Loop Outpost", "A lonely outpost faces nowhere in particular.", "", nil, 0),
		)
		archive = "e2e-five-room-map-debts"
	} else if opts.Autorecord {
		// Keep the physical world unchanged but seed only the confirmed anchor.
		// The first E movement therefore lands in a real, complete room that is
		// deliberately absent from the active map set.
		rooms = allRooms[:1]
		archive = "e2e-autorecord-unseeded-target"
	}
	importedID, err := store.CreateMapSet(storage.MapSetInput{
		Name:          "Five Room Loop E2E source",
		SourceArchive: archive,
		ZoneCount:     1,
		RoomCount:     len(rooms),
		Rooms:         rooms,
	})
	if err != nil {
		return Result{}, fmt.Errorf("create five-room source: %w", err)
	}
	mapSetID, err := store.ForkMapSet(importedID)
	if err != nil {
		return Result{}, fmt.Errorf("fork editable fixture: %w", err)
	}
	if err := store.SetActiveMapSetID(session.ID, mapSetID); err != nil {
		return Result{}, fmt.Errorf("activate fixture map: %w", err)
	}
	if opts.HiddenHatch {
		door, delay := true, 2000
		for _, edge := range []struct {
			cell storage.EdgeCell
			dir  string
			cmd  string
		}{
			{storage.EdgeCell{Zone: fiveroom.HatchZone, X: 0, Y: -1, L: 0}, "D", "повернуть рычаг"},
			{storage.EdgeCell{Zone: fiveroom.HatchZone, X: 0, Y: -1, L: -1}, "U", "нажать кнопку"},
		} {
			cmd := edge.cmd
			_, found, applyErr := store.ApplyTopologyOp(mapSetID, storage.TopologyOp{
				Kind: storage.TopoSetEdgeAttrs, Zone: edge.cell.Zone, X: edge.cell.X, Y: edge.cell.Y, L: edge.cell.L, Dir: edge.dir,
				Attrs: storage.EdgeAttrPatch{Door: &door, OpenCmd: &cmd, OpenDelayMS: &delay},
			})
			if applyErr != nil || !found {
				return Result{}, fmt.Errorf("seed delayed hatch %s: found=%t: %w", edge.dir, found, applyErr)
			}
		}
	}

	if opts.DeathTrap && opts.DeathTrapTarget {
		dt := true
		if _, err := store.UpsertRoomAnnotation(mapSetID, fiveroom.DeathTrapZone, -2, 0, 0, storage.AnnotationFields{DT: &dt}); err != nil {
			return Result{}, fmt.Errorf("mark the deadly cell: %w", err)
		}
	}

	if opts.MapDebts {
		if err := seedMapDebts(store, mapSetID); err != nil {
			return Result{}, err
		}
	}

	resultRooms := map[int]storage.EdgeCell{
		1: {Zone: Zone, X: 0, Y: 0, L: 0},
		2: {Zone: Zone, X: 0, Y: 1, L: 0},
		3: {Zone: Zone, X: 0, Y: 2, L: 0},
		4: {Zone: Zone, X: 1, Y: 2, L: 0},
		5: {Zone: Zone, X: 1, Y: 1, L: 0},
	}
	if walk != nil {
		resultRooms = map[int]storage.EdgeCell{1: {Zone: walk.Zone, X: 0, Y: 0, L: 0}}
	}
	if opts.OneWayRavine {
		resultRooms = map[int]storage.EdgeCell{
			1: {Zone: fiveroom.RavineZone, X: 0, Y: 0, L: 0},
			2: {Zone: fiveroom.RavineZone, X: 0, Y: -1, L: 0},
		}
	}
	if opts.Brief {
		resultRooms = map[int]storage.EdgeCell{}
		for _, id := range fiveroom.BriefRoomIDs() {
			_, x, y, l, _ := fiveroom.BriefRoom(id)
			resultRooms[id] = storage.EdgeCell{Zone: fiveroom.BriefZone, X: x, Y: y, L: l}
		}
	}
	if opts.DynamicCrate {
		resultRooms = map[int]storage.EdgeCell{
			1: {Zone: fiveroom.CrateZone, X: 0, Y: 0, L: 0},
			2: {Zone: fiveroom.CrateZone, X: -1, Y: 0, L: 0},
			3: {Zone: fiveroom.CrateZone, X: 0, Y: 0, L: -1},
		}
	}
	if opts.DoorCorridor {
		resultRooms = map[int]storage.EdgeCell{
			1: {Zone: fiveroom.DoorZone, X: 0, Y: 0, L: 0},
			2: {Zone: fiveroom.DoorZone, X: 0, Y: 1, L: 0},
		}
	}
	if opts.DeathTrap {
		resultRooms = map[int]storage.EdgeCell{
			1: {Zone: fiveroom.DeathTrapZone, X: 0, Y: 0, L: 0},
			2: {Zone: fiveroom.DeathTrapZone, X: -1, Y: 0, L: 0},
			3: {Zone: fiveroom.DeathTrapZone, X: -2, Y: 0, L: 0},
			4: {Zone: fiveroom.DeathTrapZone, X: -3, Y: 0, L: 0},
		}
		if opts.NoFly {
			for id, c := range map[int][2]int{30: {0, -1}, 31: {0, -2}, 32: {0, -3}, 33: {1, -1}, 34: {1, -2}, 35: {1, -3}} {
				resultRooms[id] = storage.EdgeCell{Zone: fiveroom.DeathTrapZone, X: c[0], Y: c[1], L: 0}
			}
		}
	}
	if opts.HiddenHatch {
		resultRooms = map[int]storage.EdgeCell{
			1: {Zone: fiveroom.HatchZone, X: 0, Y: 0, L: 0},
			2: {Zone: fiveroom.HatchZone, X: 0, Y: -1, L: 0},
			3: {Zone: fiveroom.HatchZone, X: 0, Y: -1, L: -1},
			4: {Zone: fiveroom.HatchZone, X: -1, Y: 0, L: 0},
			5: {Zone: fiveroom.HatchZone, X: -2, Y: 0, L: 0},
		}
	}

	return Result{
		SessionID: session.ID,
		MapSetID:  mapSetID,
		Rooms:     resultRooms,
	}, nil
}

func seedMapDebts(store *storage.Store, mapSetID int64) error {
	set, err := store.GetMapSet(mapSetID)
	if err != nil {
		return fmt.Errorf("read fixture revision: %w", err)
	}
	// The exact corridor the map would record for Room 1 →E Room 2.
	if _, err := store.ApplyReconciliation(mapSetID, storage.ReconciliationInput{
		Source: storage.EdgeCell{Zone: Zone, X: 0, Y: 0, L: 0}, Dir: "E",
		Target: storage.EdgeCell{Zone: Zone, X: 0, Y: 1, L: 0}, Command: "E",
		ExpectedRevision: set.TopologyRevision,
	}); err != nil {
		return fmt.Errorf("seed Room 1 corridor: %w", err)
	}
	if err := store.UpsertRoomLayouts(mapSetID, []storage.RoomLayout{{
		Zone: Zone, X: AnnexCell.X, Y: AnnexCell.Y, L: AnnexCell.L,
		DisplayX: AnnexScreen.X, DisplayY: AnnexScreen.Y, DisplayL: AnnexScreen.L,
	}}); err != nil {
		return fmt.Errorf("seed annex screen position: %w", err)
	}
	// Placement validation refuses this today, so write it the way earlier
	// versions could leave it: a row drawing the outpost on Room 4's cell.
	if err := store.DB().Exec(`INSERT INTO room_layouts (map_set_id,zone,x,y,l,display_x,display_y,display_l,pinned,updated_at)
		VALUES (?,?,?,?,?,1,2,0,0,'2026-01-01T00:00:00Z')`, mapSetID, Zone, OutpostCell.X, OutpostCell.Y, OutpostCell.L).Error; err != nil {
		return fmt.Errorf("seed legacy screen overlap: %w", err)
	}
	return nil
}

func fiveRooms() []storage.Room {
	return []storage.Room{
		room(1, 0, 0, "Loop Room 1", "The first chamber has a brass compass rose.", "E", []string{"E"}, 1<<2),
		room(2, 0, 1, "Loop Room 2", "The second chamber is lined with blue tiles.", "E W", []string{"E", "W"}, (1<<2)|(1<<3)),
		room(3, 0, 2, "Loop Room 3", "The third chamber has a narrow southern arch.", "S W", []string{"S", "W"}, (1<<1)|(1<<3)),
		room(4, 1, 2, "Loop Room 4", "The fourth chamber begins a long western tunnel.", "N W", []string{"N", "W"}, (1<<0)|(1<<3)),
		room(5, 1, 1, "Loop Room 5", "The fifth chamber lies below the first chamber.", "E N", []string{"E", "N"}, (1<<0)|(1<<2)),
	}
}

func ravineRooms() []storage.Room {
	return []storage.Room{
		roomInZone(fiveroom.RavineZone, 1, 0, 0, fiveroom.RavineSourceHint, fiveroom.RavineSourceDesc, fiveroom.RavineSourceExits, []string{"N", "W"}, (1<<0)|(1<<3)),
		roomInZone(fiveroom.RavineZone, 2, 0, -1, fiveroom.RavineTargetHint, fiveroom.RavineTargetDesc, fiveroom.RavineTargetExits, []string{"N", "S", "W"}, (1<<0)|(1<<1)|(1<<3)),
	}
}

func crateRooms() []storage.Room {
	return []storage.Room{
		roomInZone(fiveroom.CrateZone, 1, 0, 0, fiveroom.CrateBoxHint, fiveroom.CrateBoxDesc, "N", []string{"N"}, 1<<0),
		roomInZone(fiveroom.CrateZone, 2, -1, 0, fiveroom.CratePassageHint, fiveroom.CratePassageDesc, "S", []string{"S"}, 1<<1),
	}
}

func hatchRooms() []storage.Room {
	return []storage.Room{
		roomAt(fiveroom.HatchZone, 1, 0, 0, 0, fiveroom.HatchTurnHint, "Тропа огибает склон; скрытая дорожка уходит к беседке.", "N E S", []string{"N", "E", "S"}, (1<<0)|(1<<1)|(1<<2)|(1<<3)),
		roomAt(fiveroom.HatchZone, 2, 0, -1, 0, fiveroom.HatchGazeboHint, "Старая беседка скрывает люк с рычагом.", "", nil, (1<<2)|(1<<5)),
		roomAt(fiveroom.HatchZone, 3, 0, -1, -1, fiveroom.HatchDeadEndHint, "Подземный тупик; рядом с люком спрятана кнопка.", "", nil, 1<<4),
		pipeRoomAt(fiveroom.HatchZone, 4, -1, 0, 0, "Узкий тоннель", "Прямой тесный тоннель ведёт строго к северу.", "N S", (1<<0)|(1<<1)),
		roomAt(fiveroom.HatchZone, 5, -2, 0, 0, "Конец тоннеля", "Тоннель заканчивается небольшой площадкой.", "S", []string{"S"}, 1<<1),
	}
}

// briefRooms is the brief-mode gallery as a full-mode map holds it: every room
// with its description, linked by its exits.
func briefRooms() []storage.Room {
	bits := map[string]int{"N": 1 << 0, "S": 1 << 1, "E": 1 << 2, "W": 1 << 3, "U": 1 << 4, "D": 1 << 5}
	var rooms []storage.Room
	for _, id := range fiveroom.BriefRoomIDs() {
		r, x, y, l, _ := fiveroom.BriefRoom(id)
		dirs, _ := mapimport.NormExits(r.Exits)
		ch := 0
		for _, d := range dirs {
			ch |= bits[d]
		}
		rooms = append(rooms, roomAt(fiveroom.BriefZone, id, x, y, l, r.Hint, r.Desc, r.Exits, dirs, ch))
	}
	return rooms
}

func doorRooms() []storage.Room {
	court := roomInZone(fiveroom.DoorZone, 1, 0, 0, fiveroom.DoorCourtHint, fiveroom.DoorCourtDesc, fiveroom.DoorCourtExits, []string{"E"}, 1<<2)
	court.Doors = `["E"]`
	return []storage.Room{court}
}

func pipeRoomAt(zone string, tag, x, y, l int, hint, desc, exits string, ch int) storage.Room {
	room := roomAt(zone, tag, x, y, l, hint, desc, exits, nil, ch)
	room.Pipe = true
	return room
}

func room(tag, x, y int, hint, desc, exits string, edirs []string, ch int) storage.Room {
	return roomInZone(Zone, tag, x, y, hint, desc, exits, edirs, ch)
}

func roomInZone(zone string, tag, x, y int, hint, desc, exits string, edirs []string, ch int) storage.Room {
	return roomAt(zone, tag, x, y, 0, hint, desc, exits, edirs, ch)
}

func roomAt(zone string, tag, x, y, l int, hint, desc, exits string, edirs []string, ch int) storage.Room {
	return storage.Room{
		Zone: zone, X: x, Y: y, L: l,
		Tag: &tag, Hint: hint, Desc: desc, Exits: exits,
		EDirs: mustJSONStrings(edirs), Doors: "[]", Ch: ch,
	}
}

func mustJSONStrings(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	return `["` + strings.Join(values, `","`) + `"]`
}

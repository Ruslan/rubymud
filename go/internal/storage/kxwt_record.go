package storage

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
)

// TopoKxwtRecord records one room the server identified by its kxwt frame
// (Alter Aeon): the room itself when the map does not know its vnum, and the
// passage the player took into it. See KxwtRecordInput.
const TopoKxwtRecord TopologyOpKind = "kxwt_record"

// KxwtRecordInput is one kxwt observation for TopoKxwtRecord.
//
// Identity is the vnum. A room with this vnum already in the set is the
// target and is never rewritten (its text may differ from today's block by a
// changing line; the vnum settles identity). Otherwise Adopt, when set, names
// a room recorded from text before kxwt was on: it gets the vnum. Otherwise a
// room is created:
//
//   - zone: the zone holding most rooms of the server's area (kx_area), so a
//     renamed zone keeps receiving its area; else one named after the area
//     (trailing period trimmed, "Area N" when the name is empty), reused when
//     no room in it belongs to another area; with no area at all, the zone of
//     the room the player came from.
//   - cell: the server's coordinates relative to a room of the zone that has
//     them and the same tile size (north is y+1 there, x−1 on the grid; east
//     is x+1 there, y+1 on the grid; z is the level). Positions are tile
//     corners on a fine global grid, so an xsize×ysize room steps by its size
//     and one tile is one cell. The first room of an empty zone goes to
//     (0,0). A negative plane, no such room, rooms of another size only, a
//     position that is not a whole number of tiles away, or a cell already
//     taken falls back to a step from the room the player came from, then to
//     the nearest free cell around it; Result.Note says so.
//
// The passage: Dir (a step) records an exact corridor from the source room,
// and its reverse when the target prints the way back; Command (a portal,
// "enter tree") records a manual portal with that command. Neither replaces
// an existing hand-drawn or recorded face; an existing passage is kept.
type KxwtRecordInput struct {
	Vnum     int64
	Area     int64
	AreaName string
	X, Y, Z  int
	Plane    int
	HasPos   bool
	// XSize/YSize: the room's tile size; 0 is read as 1.
	XSize, YSize int
	Fields   RoomFields
	// FromVnum / FromCell: the room the player came from, by vnum or (when it
	// has none) by cell. Zero/nil: no passage is recorded.
	FromVnum int64
	FromCell *EdgeCell
	Dir      string
	Command  string
	Adopt    *EdgeCell

	RecordBatchID string
	RecordOrigin  string
	Result        *KxwtRecordResult
}

// KxwtRecordResult says what TopoKxwtRecord did.
type KxwtRecordResult struct {
	Cell    EdgeCell `json:"cell"`
	Created bool     `json:"created,omitempty"`
	Adopted bool     `json:"adopted,omitempty"`
	// Edge is "corridor", "portal" or "" (none recorded).
	Edge string `json:"edge,omitempty"`
	// Placement is "coords", "step", "nearest" or "" (an existing room).
	Placement string `json:"placement,omitempty"`
	Note      string `json:"note,omitempty"`
}

const (
	kxwtMaxAreaName = 256
	// kxwtNearestRadius bounds the free-cell search around a fallback anchor.
	kxwtNearestRadius = 8
	// kxwtMaxLevel bounds a level taken from the server's z.
	kxwtMaxLevel = 100
)

func validateKxwtRecord(in *KxwtRecordInput) error {
	if in.Vnum <= 0 {
		return fmt.Errorf("kxwt vnum is required")
	}
	if in.XSize <= 0 {
		in.XSize = 1
	}
	if in.YSize <= 0 {
		in.YSize = 1
	}
	if utf8.RuneCountInString(in.AreaName) > kxwtMaxAreaName {
		in.AreaName = string([]rune(in.AreaName)[:kxwtMaxAreaName])
	}
	in.Dir = strings.ToUpper(strings.TrimSpace(in.Dir))
	if in.Dir != "" {
		if _, ok := dirDelta[in.Dir]; !ok {
			return fmt.Errorf("invalid kxwt direction %q", in.Dir)
		}
	}
	in.Command = strings.TrimSpace(in.Command)
	if utf8.RuneCountInString(in.Command) > autorecordMaxCommand {
		return fmt.Errorf("kxwt command is too long")
	}
	if utf8.RuneCountInString(in.RecordBatchID) > autorecordMaxBatchID || utf8.RuneCountInString(in.RecordOrigin) > autorecordMaxOrigin {
		return fmt.Errorf("kxwt record provenance is too long")
	}
	if in.Fields.Hint != nil && utf8.RuneCountInString(*in.Fields.Hint) > autorecordMaxHint {
		return fmt.Errorf("kxwt room name is too long")
	}
	if in.Fields.Desc != nil && utf8.RuneCountInString(*in.Fields.Desc) > autorecordMaxDesc {
		return fmt.Errorf("kxwt room description is too long")
	}
	if in.Fields.Exits != nil && utf8.RuneCountInString(*in.Fields.Exits) > autorecordMaxExits {
		return fmt.Errorf("kxwt room exits are too long")
	}
	for _, c := range []*EdgeCell{in.FromCell, in.Adopt} {
		if c == nil {
			continue
		}
		z, err := NormalizeZoneName(c.Zone)
		if err != nil {
			return err
		}
		c.Zone = z
	}
	return nil
}

func roomCell(r Room) EdgeCell { return EdgeCell{Zone: r.Zone, X: r.X, Y: r.Y, L: r.L} }

func roomByVnumTx(tx *gorm.DB, mapSetID, vnum int64) (*Room, error) {
	if vnum <= 0 {
		return nil, nil
	}
	var r Room
	err := tx.Where("map_set_id=? AND vnum=?", mapSetID, vnum).First(&r).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func roomAtCellTx(tx *gorm.DB, mapSetID int64, c EdgeCell) (*Room, error) {
	var r Room
	err := tx.Where("map_set_id=? AND zone=? AND x=? AND y=? AND l=?", mapSetID, c.Zone, c.X, c.Y, c.L).First(&r).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// KxwtZoneName is the zone name an area's text gives: trimmed, without a
// trailing period (the server's area line is sometimes a sentence), "Area N"
// when nothing is left.
func KxwtZoneName(area int64, name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimSpace(strings.TrimRight(name, "."))
	if z, err := NormalizeZoneName(name); err == nil {
		return z
	}
	return fmt.Sprintf("Area %d", area)
}

// kxwtZoneTx picks the zone for a new room of the given area (see
// KxwtRecordInput).
func kxwtZoneTx(tx *gorm.DB, mapSetID int64, in KxwtRecordInput, source *Room) (string, error) {
	if in.Area <= 0 {
		if source != nil {
			return source.Zone, nil
		}
		return KxwtZoneName(0, in.AreaName), nil
	}
	type zoneCount struct {
		Zone string
		N    int64
	}
	var best []zoneCount
	if err := tx.Raw(`SELECT zone, count(*) AS n FROM rooms WHERE map_set_id=? AND kx_area=? GROUP BY zone ORDER BY n DESC, zone LIMIT 1`, mapSetID, in.Area).Scan(&best).Error; err != nil {
		return "", err
	}
	if len(best) == 1 {
		return best[0].Zone, nil
	}
	base := KxwtZoneName(in.Area, in.AreaName)
	for i, name := 0, base; i < 50; i++ {
		var others int64
		if err := tx.Model(&Room{}).Where("map_set_id=? AND zone=? AND kx_area IS NOT NULL AND kx_area<>?", mapSetID, name, in.Area).Count(&others).Error; err != nil {
			return "", err
		}
		if others == 0 {
			return name, nil
		}
		// Another area already owns a zone of this name: number this one.
		if i == 0 {
			name = fmt.Sprintf("%s (%d)", base, in.Area)
		} else {
			name = fmt.Sprintf("%s (%d-%d)", base, in.Area, i)
		}
	}
	return "", fmt.Errorf("no free zone name for area %d", in.Area)
}

// kxwtPlaceTx picks the cell for a new room in zone (see KxwtRecordInput).
func kxwtPlaceTx(tx *gorm.DB, mapSetID int64, zone string, in KxwtRecordInput, source *Room) (EdgeCell, string, string, error) {
	free := func(c EdgeCell) (bool, error) {
		r, err := roomAtCellTx(tx, mapSetID, c)
		return r == nil, err
	}
	note := ""
	if in.HasPos && in.Plane >= 0 {
		// An anchor: a room of this zone with the server's coordinates on the
		// same plane and of the same tile size (positions are tile corners on
		// a fine grid, so only rooms of one size step by a whole tile).
		sameSize := func(r *Room) bool { return kxSize(r.KxXSize) == in.XSize && kxSize(r.KxYSize) == in.YSize }
		var anchor *Room
		if source != nil && source.Zone == zone && source.KxX != nil && source.KxY != nil && source.KxZ != nil && source.KxPlane != nil && *source.KxPlane == in.Plane && sameSize(source) {
			anchor = source
		} else {
			// The first 256 coordinate rooms of the zone (by id) are searched
			// for one of the same size: a zone mixing sizes beyond that falls
			// back to the step. Areas are one size in practice, so it is left
			// bounded rather than indexed.
			var candidates []Room
			err := tx.Where("map_set_id=? AND zone=? AND kx_x IS NOT NULL AND kx_y IS NOT NULL AND kx_z IS NOT NULL AND kx_plane=?", mapSetID, zone, in.Plane).
				Order("id").Limit(256).Find(&candidates).Error
			if err != nil {
				return EdgeCell{}, "", "", err
			}
			for i := range candidates {
				if sameSize(&candidates[i]) {
					anchor = &candidates[i]
					break
				}
			}
			if anchor == nil && len(candidates) > 0 {
				note = fmt.Sprintf("the zone's rooms have another tile size than this %dx%d room; placed by the step", in.XSize, in.YSize)
			}
		}
		if anchor != nil {
			dx, dy := in.X-*anchor.KxX, in.Y-*anchor.KxY
			if dx%in.XSize != 0 || dy%in.YSize != 0 {
				note = fmt.Sprintf("the server's position is not a whole number of %dx%d steps from %s %d,%d,%d; placed by the step", in.XSize, in.YSize, anchor.Zone, anchor.X, anchor.Y, anchor.L)
				anchor = nil
			}
		}
		var cell EdgeCell
		ok := false
		if anchor != nil {
			// North is y+1 there and x−1 on the grid; east is x+1 there and y+1
			// on the grid; one tile is one cell.
			cell = EdgeCell{Zone: zone, X: anchor.X - (in.Y-*anchor.KxY)/in.YSize, Y: anchor.Y + (in.X-*anchor.KxX)/in.XSize, L: clampKxwtLevel(anchor.L + (in.Z - *anchor.KxZ))}
			ok = true
		} else if note == "" {
			var n int64
			if err := tx.Model(&Room{}).Where("map_set_id=? AND zone=?", mapSetID, zone).Count(&n).Error; err != nil {
				return EdgeCell{}, "", "", err
			}
			if n == 0 {
				l := in.Z
				if l > kxwtMaxLevel || l < -kxwtMaxLevel {
					l = 0
				}
				cell, ok = EdgeCell{Zone: zone, X: 0, Y: 0, L: l}, true
			} else {
				note = "no room of this zone has the server's coordinates; placed by the step"
			}
		}
		if ok {
			isFree, err := free(cell)
			if err != nil {
				return EdgeCell{}, "", "", err
			}
			if isFree {
				return cell, "coords", "", nil
			}
			note = fmt.Sprintf("the server's coordinates point at %s %d,%d,%d, which another room holds; placed by the step", cell.Zone, cell.X, cell.Y, cell.L)
		}
	} else if in.HasPos {
		note = "the server marks these coordinates unreliable (negative plane); placed by the step"
	}
	// Step from the room the player came from, when it is in this zone.
	var around EdgeCell
	if source != nil && source.Zone == zone {
		around = roomCell(*source)
		if in.Dir != "" {
			c := around.step(in.Dir)
			isFree, err := free(c)
			if err != nil {
				return EdgeCell{}, "", "", err
			}
			if isFree {
				return c, "step", note, nil
			}
		}
	} else {
		around = EdgeCell{Zone: zone}
	}
	for r := 1; r <= kxwtNearestRadius; r++ {
		for dx := -r; dx <= r; dx++ {
			for dy := -r; dy <= r; dy++ {
				if dx != -r && dx != r && dy != -r && dy != r {
					continue
				}
				c := EdgeCell{Zone: zone, X: around.X + dx, Y: around.Y + dy, L: around.L}
				isFree, err := free(c)
				if err != nil {
					return EdgeCell{}, "", "", err
				}
				if isFree {
					if note == "" {
						note = "placed at the nearest free cell"
					} else {
						note += " (nearest free cell)"
					}
					return c, "nearest", note, nil
				}
			}
		}
	}
	if isFree, err := free(around); err != nil {
		return EdgeCell{}, "", "", err
	} else if isFree {
		return around, "nearest", note, nil
	}
	return EdgeCell{}, "", "", fmt.Errorf("no free cell near %s %d,%d,%d", around.Zone, around.X, around.Y, around.L)
}

func (s *Store) kxwtRecordWithSnapshotTx(tx *gorm.DB, mapSetID int64, in KxwtRecordInput) (before TopologyBefore, found bool, err error) {
	if err = validateKxwtRecord(&in); err != nil {
		return before, false, err
	}
	var res KxwtRecordResult
	defer func() {
		if err == nil && in.Result != nil {
			*in.Result = res
		}
	}()

	// The room the player came from.
	source, err := roomByVnumTx(tx, mapSetID, in.FromVnum)
	if err != nil {
		return before, false, err
	}
	if source == nil && in.FromCell != nil {
		if source, err = roomAtCellTx(tx, mapSetID, *in.FromCell); err != nil {
			return before, false, err
		}
	}

	target, err := roomByVnumTx(tx, mapSetID, in.Vnum)
	if err != nil {
		return before, false, err
	}
	kxCols := func() map[string]any {
		cols := map[string]any{"vnum": in.Vnum}
		if in.Area > 0 {
			cols["kx_area"] = in.Area
		}
		if in.HasPos {
			cols["kx_x"], cols["kx_y"], cols["kx_z"], cols["kx_plane"] = in.X, in.Y, in.Z, in.Plane
			cols["kx_xsize"], cols["kx_ysize"] = in.XSize, in.YSize
		}
		return cols
	}
	var targetCell EdgeCell
	switch {
	case target != nil:
		targetCell = roomCell(*target)
		snap, e := snapshotRoom(tx, mapSetID, targetCell.Zone, targetCell.X, targetCell.Y, targetCell.L)
		if e != nil {
			return before, false, e
		}
		before.Rooms = append(before.Rooms, snap)
	case in.Adopt != nil:
		adopt, e := roomAtCellTx(tx, mapSetID, *in.Adopt)
		if e != nil {
			return before, false, e
		}
		if adopt == nil || adopt.Vnum != nil {
			return before, false, fmt.Errorf("the room to give vnum %d is gone or has another vnum", in.Vnum)
		}
		targetCell = roomCell(*adopt)
		before.Rooms = append(before.Rooms, RoomSnapshot{Existed: true, Room: *adopt})
		if e := tx.Model(&Room{}).Where("id=?", adopt.ID).Updates(kxCols()).Error; e != nil {
			return before, false, e
		}
		res.Adopted = true
	default:
		if in.Fields.Hint == nil || strings.TrimSpace(*in.Fields.Hint) == "" || in.Fields.Desc == nil || in.Fields.Exits == nil {
			return before, false, fmt.Errorf("a new room needs its name, description and exits")
		}
		zone, e := kxwtZoneTx(tx, mapSetID, in, source)
		if e != nil {
			return before, false, e
		}
		cell, placement, note, e := kxwtPlaceTx(tx, mapSetID, zone, in, source)
		if e != nil {
			return before, false, e
		}
		targetCell = cell
		snap, e := snapshotRoom(tx, mapSetID, cell.Zone, cell.X, cell.Y, cell.L)
		if e != nil {
			return before, false, e
		}
		before.Rooms = append(before.Rooms, snap)
		res.Created, res.Placement, res.Note = true, placement, note
	}
	res.Cell = targetCell

	// The passage: snapshot everything it may touch before any write.
	edgeFrom := source != nil && roomCell(*source) != targetCell && (in.Dir != "" || in.Command != "")
	cells := []EdgeCell{targetCell}
	if source != nil {
		srcSnap, e := snapshotRoom(tx, mapSetID, source.Zone, source.X, source.Y, source.L)
		if e != nil {
			return before, false, e
		}
		if roomCell(*source) != targetCell {
			before.Rooms = append(before.Rooms, srcSnap)
			cells = append(cells, roomCell(*source))
		}
	}
	if before.Manual, err = captureManualEdgesTx(tx, mapSetID, cells); err != nil {
		return before, false, err
	}
	var faces []struct {
		cell EdgeCell
		dir  string
	}
	if edgeFrom && in.Dir != "" {
		faces = append(faces, struct {
			cell EdgeCell
			dir  string
		}{roomCell(*source), in.Dir}, struct {
			cell EdgeCell
			dir  string
		}{targetCell, oppositeDir[in.Dir]})
		for _, f := range faces {
			var row MapEdge
			fe := tx.Where("map_set_id=? AND kind IN ? AND from_zone=? AND from_x=? AND from_y=? AND from_l=? AND dir=?",
				mapSetID, []string{EdgeKindGrid, EdgeKindCorridor}, f.cell.Zone, f.cell.X, f.cell.Y, f.cell.L, f.dir).First(&row).Error
			if fe != nil && fe != gorm.ErrRecordNotFound {
				return before, false, fe
			}
			before.Faces = append(before.Faces, DirectionalFaceSnapshot{Cell: f.cell, Dir: f.dir, Existed: fe == nil, Edge: row})
		}
	}

	if res.Created {
		inner := &Store{db: tx}
		if _, _, e := inner.upsertRoomWithSnapshot(mapSetID, targetCell.Zone, targetCell.X, targetCell.Y, targetCell.L, in.Fields); e != nil {
			return before, false, e
		}
		cols := kxCols()
		cols["verification_state"] = "provisional"
		cols["record_source"] = EdgeSourceAutorecord
		cols["record_batch_id"] = in.RecordBatchID
		cols["recorded_at"] = nowSQLiteTime()
		cols["record_origin"] = in.RecordOrigin
		if e := tx.Model(&Room{}).Where("map_set_id=? AND zone=? AND x=? AND y=? AND l=?", mapSetID, targetCell.Zone, targetCell.X, targetCell.Y, targetCell.L).Updates(cols).Error; e != nil {
			return before, false, e
		}
	}

	if edgeFrom {
		srcCell := roomCell(*source)
		if in.Dir != "" {
			added, note, e := kxwtCorridorTx(tx, mapSetID, srcCell, targetCell, in.Dir, in.Command)
			if e != nil {
				return before, false, e
			}
			if added {
				res.Edge = "corridor"
			}
			if note != "" {
				res.Note = joinNote(res.Note, note)
			}
		} else {
			added, e := kxwtPortalTx(tx, mapSetID, srcCell, targetCell, in.Command)
			if e != nil {
				return before, false, e
			}
			if added {
				res.Edge = "portal"
			}
		}
	}
	return before, true, nil
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// kxwtCorridorTx records the step src→dst in dir as an exact corridor, and
// the way back only when dst prints it (a new room's exits are its block's):
// a one-way step (a chute) gets no made-up reverse corridor. An existing
// face is replaced only when it is a derived grid face; one that already
// leads to dst is kept as it is.
func kxwtCorridorTx(tx *gorm.DB, mapSetID int64, src, dst EdgeCell, dir, command string) (bool, string, error) {
	faceTo := func(cell EdgeCell, d string) (*MapEdge, error) {
		var row MapEdge
		err := tx.Where("map_set_id=? AND kind IN ? AND from_zone=? AND from_x=? AND from_y=? AND from_l=? AND dir=?",
			mapSetID, []string{EdgeKindGrid, EdgeKindCorridor}, cell.Zone, cell.X, cell.Y, cell.L, d).First(&row).Error
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &row, nil
	}
	leadsTo := func(e *MapEdge, c EdgeCell) bool {
		return e != nil && e.ToZone != nil && e.ToX != nil && e.ToY != nil && e.ToL != nil &&
			*e.ToZone == c.Zone && *e.ToX == c.X && *e.ToY == c.Y && *e.ToL == c.L
	}
	srcRoom, err := roomAtCellTx(tx, mapSetID, src)
	if err != nil || srcRoom == nil {
		return false, "", err
	}
	dstRoom, err := roomAtCellTx(tx, mapSetID, dst)
	if err != nil || dstRoom == nil {
		return false, "", err
	}
	if command == "" {
		command = strings.ToLower(dir)
	}
	reverse := oppositeDir[dir]
	type want struct {
		from, to EdgeCell
		dir, cmd string
		door     bool
	}
	wants := []want{{src, dst, dir, command, roomRecordsDoor(*srcRoom, dir)}}
	if containsDirLetter(decodeStrArray(dstRoom.EDirs), reverse) {
		wants = append(wants, want{dst, src, reverse, strings.ToLower(reverse), roomRecordsDoor(*dstRoom, reverse)})
	}
	added := false
	note := ""
	for i, w := range wants {
		face, err := faceTo(w.from, w.dir)
		if err != nil {
			return false, "", err
		}
		if leadsTo(face, w.to) && !autorecordFaceReplaceable(*face) {
			// Already a recorded or hand-drawn passage there. A derived grid
			// face that leads there is replaced by the exact corridor below,
			// like OBS does: the step proved it.
			continue
		}
		if face != nil && !autorecordFaceReplaceable(*face) {
			if i == 0 {
				note = fmt.Sprintf("%s of %s %d,%d,%d already leads elsewhere; passage not recorded", w.dir, w.from.Zone, w.from.X, w.from.Y, w.from.L)
				return false, note, nil
			}
			continue
		}
		if face != nil {
			if err := tx.Delete(&MapEdge{}, face.ID).Error; err != nil {
				return false, "", err
			}
		}
		toZone, toX, toY, toL := w.to.Zone, w.to.X, w.to.Y, w.to.L
		row := MapEdge{MapSetID: mapSetID, Kind: EdgeKindCorridor, Source: EdgeSourceAutorecord, Passable: true,
			FromZone: w.from.Zone, FromX: w.from.X, FromY: w.from.Y, FromL: w.from.L,
			Dir: w.dir, ToZone: &toZone, ToX: &toX, ToY: &toY, ToL: &toL, Command: w.cmd,
			EdgeAttrs: EdgeAttrs{Weight: 1, Door: w.door}}
		if err := tx.Create(&row).Error; err != nil {
			return false, "", err
		}
		if i == 0 {
			added = true
		}
	}
	return added, note, nil
}

func containsDirLetter(list []string, d string) bool {
	for _, x := range list {
		if x == d {
			return true
		}
	}
	return false
}

// kxwtPortalTx records a manual portal src→dst with command unless one with
// that command already leads there.
func kxwtPortalTx(tx *gorm.DB, mapSetID int64, src, dst EdgeCell, command string) (bool, error) {
	command, err := validatePortalCommand(command)
	if err != nil {
		return false, err
	}
	var n int64
	if err := tx.Model(&MapEdge{}).Where("map_set_id=? AND kind=? AND from_zone=? AND from_x=? AND from_y=? AND from_l=? AND to_zone=? AND to_x=? AND to_y=? AND to_l=? AND lower(command)=lower(?)",
		mapSetID, EdgeKindSeam, src.Zone, src.X, src.Y, src.L, dst.Zone, dst.X, dst.Y, dst.L, command).Count(&n).Error; err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	order, err := nextPortalOrderTx(tx, mapSetID, src)
	if err != nil {
		return false, err
	}
	e := MapEdge{MapSetID: mapSetID, Kind: EdgeKindSeam, Source: EdgeSourceManual, Passable: true,
		FromZone: src.Zone, FromX: src.X, FromY: src.Y, FromL: src.L,
		Command: command, TargetZone: dst.Zone, SeamOrder: order, EdgeAttrs: EdgeAttrs{Weight: 1}}
	e.SetTo(&dst)
	if err := insertEdges(tx, []MapEdge{e}); err != nil {
		return false, err
	}
	return true, nil
}

// clampKxwtLevel keeps a level derived from the server's z within
// ±kxwtMaxLevel.
func clampKxwtLevel(l int) int {
	if l > kxwtMaxLevel {
		return kxwtMaxLevel
	}
	if l < -kxwtMaxLevel {
		return -kxwtMaxLevel
	}
	return l
}

// kxSize reads a stored tile size; a room recorded without one is 1×1.
func kxSize(v *int) int {
	if v == nil || *v <= 0 {
		return 1
	}
	return *v
}

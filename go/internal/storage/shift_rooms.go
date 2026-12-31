package storage

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"gorm.io/gorm"

	"rubymud/go/internal/mapimport"
)

// TopoShiftRooms («Удлинить проход», «Сдвинуть…», mud_rooms_shift) moves a set
// of rooms of one zone k cells north, south, east or west, every room in its own
// level, and fills every passage the move stretches with k legacy pipe cells —
// the corridor format an imported .mm2 map uses for a passage that is long in
// the game (see TopoAddRoom). It is how a map recorded with a passage too short
// is fixed after the fact: the rooms beyond it no longer collide with the rest.
//
// WHAT MOVES WITH A ROOM. Everything keyed by a moved room's coordinate:
//   - the room row itself (its id is kept, so room_images, keyed by rooms.id,
//     travel without a rewrite; mutable_exits, the vnum and the kxwt fields are
//     columns of the row; dx/dy/dl are the importer's legacy fields and are left
//     as imported, as the zone move leaves them);
//   - every map_edges row with an endpoint in the set: grid rows, exact
//     corridors, seams and portals, from either side and from any zone
//     (shiftEdgeRow says how each kind follows);
//   - room_annotations (death-trap marks and their conditions, hazard,
//     strategy, notes, battle log, bookmarks) on a moved room, plus a mark on an
//     EMPTY cell that borders the set and nothing else (the zone move's rule,
//     annotationsCarriedWith);
//   - room_inhabitants placements on a moved room;
//   - room_layouts of a moved room, its display coordinate shifted too.
//
// THE BOUNDARY. A passage between a moved room and one that stays is judged by
// its direction seen from the moved room:
//   - opposite to the shift (the moved room goes away from it): it is stretched.
//     The k cells between become pipe cells, so the run is one corridor walked
//     with one step (routes collapse it, the tracker skips it). A pipe run the
//     passage already ran through is simply extended by the new cells, and pipe
//     cells inside the set move with it like any room.
//   - along the shift (the moved room would run into it): refused, the passage
//     would be compressed or crossed.
//   - any other direction (sideways, diagonal, up/down): refused, it would break.
//
// A hand-drawn grid row keeps its face (the cell and direction it leaves by) and
// is re-pointed at the face's new grid neighbour, the first or last cell of the
// corridor: manual grid rows only ever join grid neighbours. An exact corridor
// keeps its exact endpoints — the recorded landing follows the room — so it
// stays one hop over the new corridor. A passage taken by a hand-drawn
// traversal phrase is refused, as TopoAddRoom refuses a command on a long
// passage: a phrase never folds a pipe run (collapsePipeRuns).
//
// The whole write is one transaction under one revision bump and one undo entry
// (ShiftBefore) that restores every row it touched.
const TopoShiftRooms TopologyOpKind = "shift_rooms"

const (
	// ShiftMaxDistance bounds k. It matches AddRoomMaxLength's reason: a
	// stretched passage gains k pipe cells, and the tracker skips at most
	// ShiftMaxPipeRun consecutive pipe cells.
	ShiftMaxDistance = 30
	// ShiftMaxRooms is the zone move's selection cap, which is also the
	// selection UI's: it bounds the request, the in-memory plan and the undo
	// snapshot (rooms are recorded by coordinate only; the edges near the moved
	// rooms are recorded whole).
	ShiftMaxRooms = zoneSelectionCap
	// ShiftCoordLimit is the coordinate range a shifted or created cell must
	// stay inside (|x|,|y| ≤ limit). No map comes anywhere near it; it keeps
	// coordinates far from integer overflow and exact in a JS number, and the
	// canvas arithmetic (coordinate × cell size × zoom) well inside float range.
	ShiftCoordLimit = 1_000_000
	// ShiftMaxPipeRun is the longest pipe run a stretch may leave on a stretched
	// line: the tracker's dead-reckoning skip (mapper.maxPipeSkip) covers at most
	// this many consecutive pipe cells; mapper tests pin the two together.
	ShiftMaxPipeRun = 32
	// shiftRefusalCellCap bounds the cells a refusal names.
	shiftRefusalCellCap = 100
)

// Refusals of TopoShiftRooms; a ShiftRefusal names the cells and unwraps to one.
var (
	ErrShiftEmpty            = errors.New("no rooms to shift")
	ErrShiftTooMany          = errors.New("too many rooms to shift")
	ErrShiftRoomMissing      = errors.New("a room to shift is not on the map")
	ErrShiftBadDirection     = errors.New("shift direction must be N, S, E or W")
	ErrShiftDistance         = errors.New("shift distance must be between 1 and 30")
	ErrShiftOccupied         = errors.New("a cell the shift needs already holds a room that does not move")
	ErrShiftOverlay          = errors.New("a cell the shift needs carries a note, inhabitant or layout that does not move")
	ErrShiftBreaks           = errors.New("a passage between the moved rooms and the rest is not along the shift and would break")
	ErrShiftCompresses       = errors.New("a passage between the moved rooms and the rest lies ahead of them and would be compressed")
	ErrShiftPhrase           = errors.New("a stretched passage is taken by a traversal command")
	ErrShiftPipeRun          = errors.New("a stretched corridor would be longer than 32 cells")
	ErrShiftRange            = errors.New("a shifted cell would leave the coordinate range")
	ErrShiftNoPassage        = errors.New("no passage from the room in that direction")
	ErrShiftLoop             = errors.New("the room is reachable from the far side of the passage")
	ErrShiftDisplayCollision = errors.New("a shifted room would be drawn over another room")
	ErrShiftNewPassage       = errors.New("the shift would join rooms by a passage the map does not have")
	ErrShiftDTGuard          = errors.New("the shift would take the death-trap guard off a step into a trap")
	ErrShiftStaleRevision    = errors.New("stale topology revision")
)

// ShiftRefusal names the cells (and, for a passage, the direction seen from
// the first cell) a refusal is about. It unwraps to one of the ErrShift*.
type ShiftRefusal struct {
	Err       error
	Cells     []ZoneCoord
	Dir       string
	Truncated bool
}

func (e *ShiftRefusal) Error() string {
	if len(e.Cells) == 0 {
		return e.Err.Error()
	}
	parts := make([]string, 0, len(e.Cells))
	for _, c := range e.Cells {
		parts = append(parts, fmt.Sprintf("%d,%d,%d", c.X, c.Y, c.L))
	}
	more := ""
	if e.Truncated {
		more = ", …"
	}
	if e.Dir != "" {
		return fmt.Sprintf("%v (%s %s%s)", e.Err, parts[0], e.Dir, more)
	}
	return fmt.Sprintf("%v: %s%s", e.Err, strings.Join(parts, "; "), more)
}

func (e *ShiftRefusal) Unwrap() error { return e.Err }

// ShiftRoomsInput is the TopoShiftRooms payload. Exactly one of Rooms (the
// explicit set, «Сдвинуть…» on a selection) and From (the quick form,
// «Удлинить проход…»: the passage leaving From in Dir; the set is everything
// reachable from its far side without crossing it) is given.
type ShiftRoomsInput struct {
	Zone     string
	Rooms    []ZoneCoord
	From     *ZoneCoord
	Dir      string
	Distance int
	// RecordOrigin names who wrote the pipe cells ("session:N").
	RecordOrigin string
	// ExpectedRevision, when set, refuses the write if the set's topology
	// revision is no longer this value (ErrShiftStaleRevision).
	ExpectedRevision *int64
	// LineFallback lets the quick form (From) fall back to the line when the
	// far side leads back to From (a loop): the set becomes every room of the
	// zone, on every floor, strictly beyond the line between From and the next
	// cell in Dir. A preview always plans the fallback (and says so,
	// ShiftRoomsPlan.LineFallback); a write needs this flag, so pushing a whole
	// part of the zone is always asked for explicitly.
	LineFallback bool
	// GuardCheck, when set, judges the zone before and after the shift (inside
	// the write's transaction; for a preview, in one rolled back) and returns
	// the death-trap cells whose step guard the shift would lose: the shift is
	// then refused (ErrShiftDTGuard). The session sets mapper.ShiftStepGuardsLost
	// — the guard's own step computation, which storage cannot import.
	GuardCheck func(zone string, before, after ShiftGuardState) []ZoneCoord `json:"-"`
	// Result is filled inside the transaction (optional).
	Result *ShiftRoomsPlan
	// prepared is set by ApplyTopologyOp: the plan and verdict made before
	// the write lock (prepareShift).
	prepared *shiftPrepared
}

// ShiftPassage is one stretched passage: Stay is the room that stays, Moved
// the room that goes away from it (its coordinate before the shift), Dir the
// direction from Stay to Moved (the shift direction).
type ShiftPassage struct {
	Stay  ZoneCoord `json:"stay"`
	Moved ZoneCoord `json:"moved"`
	Dir   string    `json:"dir"`
	// Extended: the passage already ran through pipe cells on one side, so the
	// new cells lengthen an existing corridor.
	Extended bool `json:"extended,omitempty"`
}

// ShiftRoomsPlan is what a shift moves and creates; the dry run returns it and
// the write fills it (Revision then is the revision the write committed).
type ShiftRoomsPlan struct {
	Revision    int64          `json:"revision"`
	Zone        string         `json:"zone"`
	Dir         string         `json:"dir"`
	Distance    int            `json:"distance"`
	Moved       []ZoneCoord    `json:"moved"`
	Pipes       []ZoneCoord    `json:"pipes"`
	Passages    []ShiftPassage `json:"passages"`
	Annotations int            `json:"annotations"`
	Inhabitants int            `json:"inhabitants"`
	Layouts     int            `json:"layouts"`
	// Portals counts the seams, portals and cross-zone grid contacts with an
	// end in the set: their exact endpoint follows the room.
	Portals int `json:"portals"`
	// DTCopies are the cells that get a copy of a death-trap mark (with its
	// condition) so a step that led into the marked empty cell is still
	// guarded from both sides: the moved room's step now faces the copy, the
	// staying room's step still faces the original (copyDeathTrapMarks).
	DTCopies []ZoneCoord `json:"dt_copies"`
	// LineFallback: the passage is part of a loop, so the set is every room of
	// the zone beyond the line (ShiftRoomsInput.LineFallback).
	LineFallback bool `json:"line_fallback"`
}

// Delta is the plan's move in cells (x, y); a shift never changes the level.
func (p ShiftRoomsPlan) Delta() (dx, dy int) {
	d := dirDelta[p.Dir]
	return d.dx * p.Distance, d.dy * p.Distance
}

// ShiftBefore is the undo payload of one TopoShiftRooms. Rooms are recorded by
// coordinate only: the write changes nothing else on them. Edges are recorded
// whole: every row with an end in Cells, the neighbourhood the write can touch.
type ShiftBefore struct {
	Zone   string
	DX, DY int
	Moved  []ZoneCoord // before the shift
	Pipes  []ZoneCoord
	Cells  []ZoneCoord
	Edges  []MapEdge
	// EmptyAnnotationIDs are the marks on empty cells that went with the set;
	// undo brings them back by id (the room cells cover the others).
	EmptyAnnotationIDs []int64
	// DTMarks are the death-trap fields the write set (copyDeathTrapMarks):
	// undo puts each row's prior fields back, and deletes a row it inserted
	// only when nothing else has been written on it since.
	DTMarks []ShiftDTMark
}

// ShiftGuardState is one zone as GuardCheck sees it: its rooms (pipes
// included), the map rows with an end in it and its annotations.
type ShiftGuardState struct {
	Rooms       []Room
	Edges       []MapEdge
	Annotations []RoomAnnotation
}

// hasDeathTraps: does the zone hold a death trap (a native is_dt room or a
// dt annotation)? Without one no step has a guard to lose, and the guard check
// — and a preview's rolled-back write for it — is skipped.
func (d shiftData) hasDeathTraps() bool {
	for _, r := range d.rooms {
		if r.IsDT {
			return true
		}
	}
	for _, a := range d.annotations {
		if a.DT {
			return true
		}
	}
	return false
}

func shiftGuardState(d shiftData) ShiftGuardState {
	return ShiftGuardState{Rooms: d.rooms, Edges: d.edges, Annotations: d.annotations}
}

// errShiftRaced: the zone changed between a shift's plan (and guard check),
// made on a read snapshot, and its write transaction. ApplyTopologyOp plans
// again; after shiftRaceRetries it answers ErrShiftStaleRevision.
var errShiftRaced = errors.New("shift: the zone changed since it was planned")

const shiftRaceRetries = 3

// shiftPrepared is a shift planned and judged outside any write transaction:
// the zone as the plan read it and the plan. The write applies p only when
// the zone it reads under the write lock is exactly d (deep equality, ids
// included), so the verdict is the one for the rows it writes.
type shiftPrepared struct {
	d shiftData
	p shiftPlan
}

// prepareShift loads the zone on a read snapshot (no write lock), plans the
// shift and runs the guard check on the zone after it, built in memory
// (shiftAfterState) — outside any transaction. It returns the plan as far as
// it got with any refusal.
func (s *Store) prepareShift(mapSetID int64, in ShiftRoomsInput, preview bool) (shiftPrepared, error) {
	var prep shiftPrepared
	err := s.readSnapshot(func(tx *gorm.DB) error {
		d, e := loadShiftDataTx(tx, mapSetID, in.Zone)
		if e != nil {
			return e
		}
		prep.d = d
		if !preview && in.ExpectedRevision != nil && d.revision != *in.ExpectedRevision {
			return fmt.Errorf("%w: expected %d, current %d", ErrShiftStaleRevision, *in.ExpectedRevision, d.revision)
		}
		prep.p, e = planShift(d, in, preview)
		return e
	})
	if err != nil {
		return prep, err
	}
	return prep, checkShiftGuard(in, prep.d, prep.p)
}

// checkShiftGuard runs in.GuardCheck on the zone before (d) and after the
// planned shift, both in memory. A zone without a death trap has no guard to
// lose and is not judged.
func checkShiftGuard(in ShiftRoomsInput, d shiftData, p shiftPlan) error {
	if in.GuardCheck == nil || !d.hasDeathTraps() {
		return nil
	}
	lost := in.GuardCheck(in.Zone, shiftGuardState(d), shiftAfterState(d, p, in))
	if len(lost) == 0 {
		return nil
	}
	cells := make([]EdgeCell, len(lost))
	for i, c := range lost {
		cells[i] = EdgeCell{in.Zone, c.X, c.Y, c.L}
	}
	return refusal(ErrShiftDTGuard, "", cells...)
}

// shiftPipeRoom is a corridor cell the shift writes, exactly as the importer
// and TopoAddRoom write them; shiftAfterState builds the same row in memory.
func shiftPipeRoom(mapSetID int64, in ShiftRoomsInput, c EdgeCell, recordedAt *SQLiteTime) Room {
	ch, axis, _ := pipeAxisCh(in.Dir)
	return Room{
		MapSetID: mapSetID, Zone: in.Zone, X: c.X, Y: c.Y, L: c.L,
		EDirs: "[]", Doors: "[]", MutableExits: "[]",
		Pipe: true, Ch: ch, Exits: axis, Fingerprint: mapimport.Fingerprint("", "", axis),
		VerificationState: RoomVerificationProvisional, RecordSource: RoomRecordSourceManual,
		RecordedAt: recordedAt, RecordOrigin: in.RecordOrigin,
	}
}

// shiftAfterState is the zone after the planned shift, built in memory from
// the zone before it (d) the way applyShiftPlanTx writes it: rooms moved and
// corridor cells added, rows dropped and moved, the derived grid rows around
// the recomputed cells derived again (recomputeEdgesTx), annotations moved and
// the death-trap mark copies set. TestShiftAfterStateMatchesTheWrite holds it
// to the rows the write leaves.
func shiftAfterState(d shiftData, p shiftPlan, in ShiftRoomsInput) ShiftGuardState {
	zone := in.Zone
	moved := make(map[EdgeCell]bool, len(p.moved))
	for _, c := range p.moved {
		moved[c] = true
	}
	var mapSetID int64
	rooms := make([]Room, 0, len(d.rooms)+len(p.pipes))
	for _, r := range d.rooms {
		mapSetID = r.MapSetID
		if moved[EdgeCell{zone, r.X, r.Y, r.L}] {
			r.X, r.Y = r.X+p.dx, r.Y+p.dy
		}
		rooms = append(rooms, r)
	}
	for _, c := range p.pipes {
		rooms = append(rooms, shiftPipeRoom(mapSetID, in, c, nil))
	}

	drop := make(map[int64]bool, len(p.orphans)+len(p.moving))
	for _, id := range p.orphans {
		drop[id] = true
	}
	for _, e := range p.moving {
		drop[e.ID] = true
	}
	edges := make([]MapEdge, 0, len(d.edges)+len(p.moving))
	for _, e := range d.edges {
		if !drop[e.ID] {
			edges = append(edges, e)
		}
	}
	edges = append(edges, p.moving...)
	edges = recomputeEdgesInMemory(mapSetID, rooms, edges, p.recompute)

	annos := make([]RoomAnnotation, 0, len(d.annotations)+len(p.dtCopies))
	shifted := make(map[int64]bool, len(p.annos))
	for _, a := range p.annos {
		shifted[a.ID] = true
	}
	upgrade := make(map[int64]dtUpgrade, len(p.dtUpgrade))
	for _, u := range p.dtUpgrade {
		upgrade[u.id] = u
	}
	for _, a := range d.annotations {
		if shifted[a.ID] {
			a.X, a.Y = a.X+p.dx, a.Y+p.dy
		}
		if u, ok := upgrade[a.ID]; ok {
			a.DT, a.DTSafeVar, a.DTSafeValue = u.dt, u.safeVar, u.safeValue
		}
		annos = append(annos, a)
	}
	annos = append(annos, p.dtCopies...)
	return ShiftGuardState{Rooms: rooms, Edges: edges, Annotations: annos}
}

// recomputeEdgesInMemory is recomputeEdgesTx on rows in memory: the derived
// grid rows under the cells' faces (both directions) go, and are derived
// again from the rooms, leaving faces a manual, reconciled or corridor row
// owns alone.
func recomputeEdgesInMemory(mapSetID int64, rooms []Room, edges []MapEdge, cells []EdgeCell) []MapEdge {
	if len(cells) == 0 {
		return edges
	}
	var keys []edgeKey
	seen := map[edgeKey]bool{}
	need := map[EdgeCell]bool{}
	for _, c := range cells {
		need[c] = true
		for _, dir := range edgeDirOrder {
			nb := c.step(dir)
			need[nb] = true
			for _, k := range []edgeKey{{c, dir}, {nb, oppositeDir[dir]}} {
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
	}
	byCell := map[EdgeCell]*edgeRoom{}
	for i := range rooms {
		c := EdgeCell{rooms[i].Zone, rooms[i].X, rooms[i].Y, rooms[i].L}
		if need[c] {
			er := newGridEdgeRoom(&rooms[i])
			byCell[c] = &er
		}
	}
	derived := func(e MapEdge) bool {
		return e.Kind == EdgeKindGrid && e.Source != EdgeSourceManual && e.Source != EdgeSourceReconciled
	}
	out := edges[:0:0]
	for _, e := range edges {
		if derived(e) && seen[edgeKey{e.From(), e.Dir}] {
			continue
		}
		out = append(out, e)
	}
	taken := map[edgeKey]bool{}
	for _, e := range out {
		if ((e.Kind == EdgeKindGrid && !derived(e)) || e.Kind == EdgeKindCorridor) && need[e.From()] {
			taken[edgeKey{e.From(), e.Dir}] = true
		}
	}
	for _, k := range keys {
		r := byCell[k.cell]
		if r == nil || taken[k] {
			continue
		}
		if e, ok := deriveGridEdge(mapSetID, r, k.dir, byCell[k.cell.step(k.dir)]); ok {
			if e.Weight == 0 {
				e.Weight = 1
			}
			out = append(out, e)
		}
	}
	return out
}

// ShiftDTMark is one death-trap mark copy: the annotation row it set (by id),
// whether the write inserted that row, and the row's death-trap fields before.
type ShiftDTMark struct {
	ID        int64
	Inserted  bool
	PrevDT    bool
	PrevVar   *string
	PrevValue *string
}

// NormalizeShiftRoomsShape validates what needs no database: zone, direction,
// distance and the shape of the set. REST, MCP and the session call it before
// the write so a malformed request is refused with the storage reason.
func NormalizeShiftRoomsShape(in ShiftRoomsInput) (ShiftRoomsInput, error) {
	var err error
	if in.Zone, err = NormalizeZoneName(in.Zone); err != nil {
		return in, err
	}
	in.Dir = strings.ToUpper(strings.TrimSpace(in.Dir))
	if _, _, ok := pipeAxisCh(in.Dir); !ok {
		return in, ErrShiftBadDirection
	}
	if in.Distance < 1 || in.Distance > ShiftMaxDistance {
		return in, fmt.Errorf("%w (got %d)", ErrShiftDistance, in.Distance)
	}
	if in.From != nil && len(in.Rooms) > 0 {
		return in, fmt.Errorf("%w: give either rooms or a passage, not both", ErrShiftEmpty)
	}
	if in.From == nil {
		if len(in.Rooms) == 0 {
			return in, ErrShiftEmpty
		}
		if len(in.Rooms) > ShiftMaxRooms {
			return in, fmt.Errorf("%w (%d, at most %d)", ErrShiftTooMany, len(in.Rooms), ShiftMaxRooms)
		}
		seen := make(map[ZoneCoord]bool, len(in.Rooms))
		rooms := make([]ZoneCoord, 0, len(in.Rooms))
		for _, c := range in.Rooms {
			if !seen[c] {
				seen[c] = true
				rooms = append(rooms, c)
			}
		}
		in.Rooms = rooms
	}
	if len([]rune(in.RecordOrigin)) > autorecordMaxOrigin {
		in.RecordOrigin = string([]rune(in.RecordOrigin)[:autorecordMaxOrigin])
	}
	return in, nil
}

// shiftData is everything of one zone a shift plan reads.
type shiftData struct {
	revision    int64
	rooms       []Room
	edges       []MapEdge // every row with an end in the zone
	annotations []RoomAnnotation
	inhabitants []RoomInhabitant
	layouts     []RoomLayout
}

func loadShiftDataTx(tx *gorm.DB, mapSetID int64, zone string) (shiftData, error) {
	var d shiftData
	var err error
	if d.revision, err = topologyRevisionTx(tx, mapSetID); err != nil {
		return d, err
	}
	if err = tx.Where("map_set_id=? AND zone=?", mapSetID, zone).Order("id").Find(&d.rooms).Error; err != nil {
		return d, err
	}
	if err = tx.Where("map_set_id=? AND (from_zone=? OR to_zone=?)", mapSetID, zone, zone).Order("id").Find(&d.edges).Error; err != nil {
		return d, err
	}
	if err = tx.Where("map_set_id=? AND zone=?", mapSetID, zone).Order("id").Find(&d.annotations).Error; err != nil {
		return d, err
	}
	if err = tx.Where("map_set_id=? AND zone=?", mapSetID, zone).Order("id").Find(&d.inhabitants).Error; err != nil {
		return d, err
	}
	if err = tx.Where("map_set_id=? AND zone=?", mapSetID, zone).Order("x, y, l").Find(&d.layouts).Error; err != nil {
		return d, err
	}
	return d, nil
}

// shiftPlan is the computed shift: the public plan plus what the write needs.
type shiftPlan struct {
	public    ShiftRoomsPlan
	zone      string
	dx, dy    int
	inSet     map[EdgeCell]bool // moved rooms, before
	moved     []EdgeCell
	pipes     []EdgeCell
	recompute []EdgeCell
	cells     []EdgeCell // F: every cell whose rows the write can touch
	edges     []MapEdge  // rows with an end in cells (the undo image)
	moving    []MapEdge  // rows with an end in the set, already shifted
	orphans   []int64    // rows leaving a cell that will hold a moved room or a pipe but holds no room now
	annos     []RoomAnnotation
	emptyAnno []int64
	dtCopies  []RoomAnnotation // new rows, no id yet
	dtUpgrade []dtUpgrade      // existing rows made at least as strong as the mark
	inhabs    []RoomInhabitant
	layouts   []RoomLayout
}

// dtUpgrade raises an existing annotation's death-trap fields (by id) to at
// least a copied mark's strength; prev is what undo puts back.
type dtUpgrade struct {
	id        int64
	dt        bool
	safeVar   *string
	safeValue *string
	prev      ShiftDTMark
}

// dtStrength orders death-trap fields by how much they guard a step: none,
// a conditional trap (safe while its condition holds), an unconditional one.
func dtStrength(dt bool, safeVar *string) int {
	switch {
	case !dt:
		return 0
	case safeVar != nil:
		return 1
	default:
		return 2
	}
}

// strongerDT is the death-trap fields that guard at least as much as both:
// the stronger of the two, and for two different conditions no condition.
func strongerDT(dt bool, v, val *string, srcDT bool, sv, sval *string) (bool, *string, *string) {
	a, b := dtStrength(dt, v), dtStrength(srcDT, sv)
	switch {
	case a > b:
		return dt, v, val
	case b > a:
		return srcDT, sv, sval
	case a == 1 && !sameDT(dt, v, val, srcDT, sv, sval):
		return true, nil, nil
	default:
		return dt, v, val
	}
}

func sameDT(dt bool, v, val *string, dt2 bool, v2, val2 *string) bool {
	eq := func(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	return dt == dt2 && eq(v, v2) && eq(val, val2)
}

func zc(c EdgeCell) ZoneCoord { return ZoneCoord{X: c.X, Y: c.Y, L: c.L} }

// cellLess orders cells of one zone by level, then x, then y.
func cellLess(a, b EdgeCell) bool {
	if a.L != b.L {
		return a.L < b.L
	}
	if a.X != b.X {
		return a.X < b.X
	}
	return a.Y < b.Y
}

// uniqueCells returns cells without repeats, in their first-seen order.
func uniqueCells(cells []EdgeCell) []EdgeCell {
	seen := make(map[EdgeCell]bool, len(cells))
	out := make([]EdgeCell, 0, len(cells))
	for _, c := range cells {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

func sortCells(cells []EdgeCell) {
	sort.Slice(cells, func(i, j int) bool { return cellLess(cells[i], cells[j]) })
}

func refusal(err error, dir string, cells ...EdgeCell) *ShiftRefusal {
	r := &ShiftRefusal{Err: err, Dir: dir}
	for _, c := range cells {
		if len(r.Cells) >= shiftRefusalCellCap {
			r.Truncated = true
			break
		}
		r.Cells = append(r.Cells, zc(c))
	}
	return r
}

// shiftPassageRow reports whether e is a passable grid step or exact corridor
// between two grid-adjacent cells of zone: the passages a stretch judges and
// the quick form's reachability walks.
func shiftPassageRow(e MapEdge, zone string) (from, to EdgeCell, ok bool) {
	if !e.Passable || (e.Kind != EdgeKindGrid && e.Kind != EdgeKindCorridor) {
		return from, to, false
	}
	from = e.From()
	to, hasTo := e.To()
	if !hasTo || from.Zone != zone || to.Zone != zone || to != from.step(e.Dir) {
		return from, to, false
	}
	return from, to, true
}

// shiftReachable is the quick form's set: every room reachable from far over
// passable grid steps and exact corridors of the zone (up/down included, so a
// staircase moves with the floor it leads from; seams and portals are jumps
// and are not followed), never through the passage itself: the grid rows
// between near and far, and an exact corridor (OBS) that leaves near in dir
// or comes back into near from that side — a passage stretched before is
// such a corridor over its pipe cells, and it is no loop.
func shiftReachable(d shiftData, zone string, near, far EdgeCell, dir string, roomAt map[EdgeCell]*Room) (map[EdgeCell]bool, error) {
	back := oppositeDir[dir]
	adj := make(map[EdgeCell][]EdgeCell)
	for _, e := range d.edges {
		if !e.Passable || (e.Kind != EdgeKindGrid && e.Kind != EdgeKindCorridor) {
			continue
		}
		from := e.From()
		to, hasTo := e.To()
		if !hasTo || from.Zone != zone || to.Zone != zone || roomAt[from] == nil || roomAt[to] == nil {
			continue
		}
		if (from == near && to == far) || (from == far && to == near) {
			continue
		}
		if e.Kind == EdgeKindCorridor && ((from == near && e.Dir == dir) || (to == near && e.Dir == back)) {
			continue
		}
		adj[from] = append(adj[from], to)
		adj[to] = append(adj[to], from)
	}
	seen := map[EdgeCell]bool{far: true}
	stack := []EdgeCell{far}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, next := range adj[cur] {
			if seen[next] {
				continue
			}
			if next == near {
				return seen, refusal(ErrShiftLoop, "", near, far)
			}
			seen[next] = true
			if len(seen) > ShiftMaxRooms {
				return seen, fmt.Errorf("%w (more than %d reachable)", ErrShiftTooMany, ShiftMaxRooms)
			}
			stack = append(stack, next)
		}
	}
	return seen, nil
}

// beyondLine is the quick form's fallback set for a passage in a loop (the
// old mapper's «раздвинуть по линии»): every room of the zone, on every floor
// so stairs stay aligned, strictly beyond the line between near and the next
// cell in dir along the shift's axis. Every passage that crosses the line
// along the axis is stretched; the others are judged as always.
func beyondLine(roomAt map[EdgeCell]*Room, near EdgeCell, dir string) map[EdgeCell]bool {
	d := dirDelta[dir]
	out := map[EdgeCell]bool{}
	for c := range roomAt {
		if (c.X-near.X)*d.dx+(c.Y-near.Y)*d.dy > 0 {
			out[c] = true
		}
	}
	return out
}

// annotationsCarriedWith is the rule that decides which annotations of zone go
// with a set of moving rooms (zone move and shift): every one on a moving room,
// and one on an EMPTY cell — typically a death trap marked on a cell nobody
// could record — that borders the set and nothing else: at least one of its six
// grid neighbours is a moving room and none is a room of the zone that stays.
// A mark between a moving room and a staying one belongs to both and stays, as
// does one with no room beside it.
func annotationsCarriedWith(all []RoomAnnotation, zone string, moving, room func(EdgeCell) bool) []RoomAnnotation {
	deltas := [][3]int{{-1, 0, 0}, {1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}}
	var out []RoomAnnotation
	for _, a := range all {
		c := EdgeCell{zone, a.X, a.Y, a.L}
		if moving(c) {
			out = append(out, a)
			continue
		}
		if room(c) {
			continue // an annotation on a room that stays
		}
		bordersSet, bordersRest := false, false
		for _, d := range deltas {
			n := EdgeCell{zone, a.X + d[0], a.Y + d[1], a.L + d[2]}
			if moving(n) {
				bordersSet = true
			} else if room(n) {
				bordersRest = true
			}
		}
		if bordersSet && !bordersRest {
			out = append(out, a)
		}
	}
	return out
}

// newPassages lists the cells the shift would join by a passage the map does
// not have: a moved room landing in front of a staying room (or a corridor
// cell landing in front of any room) where one of them has an exit that way —
// an exit that led nowhere, a dangling row, which the re-derivation would turn
// into a real passage (RoomsConnect, the derivation's own rule). The stretched
// passages themselves (intended) are not counted, nor a face a hand-drawn wall
// holds. Both cells of each new adjacency are listed, after the shift.
func (p *shiftPlan) newPassages(d shiftData, roomAt map[EdgeCell]*Room, pipeSet map[EdgeCell]bool,
	intended map[[2]EdgeCell]bool, shift func(EdgeCell) EdgeCell) []EdgeCell {
	zone := p.zone
	type occ struct {
		ch     int
		edirs  []string
		before EdgeCell // where its rows are now (walls move with a room)
		member bool     // of the moved set (its neighbours in the set are as before)
	}
	final := map[EdgeCell]occ{}
	for c, r := range roomAt {
		if !p.inSet[c] {
			final[c] = occ{ch: r.Ch, edirs: DecodeJSONStrArray(r.EDirs), before: c}
		}
	}
	var fresh []EdgeCell
	for _, c := range p.moved {
		r := roomAt[c]
		n := shift(c)
		final[n] = occ{ch: r.Ch, edirs: DecodeJSONStrArray(r.EDirs), before: c, member: true}
		fresh = append(fresh, n)
	}
	for c := range pipeSet {
		ch, _, _ := pipeAxisCh(p.public.Dir)
		final[c] = occ{ch: ch, before: c}
		fresh = append(fresh, c)
	}
	walled := map[[2]any]bool{}
	for _, e := range d.edges {
		if e.Kind == EdgeKindGrid && !e.Passable && (e.Source == EdgeSourceManual || e.Source == EdgeSourceReconciled) {
			walled[[2]any{e.From(), e.Dir}] = true
		}
	}
	var out []EdgeCell
	for _, a := range fresh {
		oa := final[a]
		for dir, dd := range dirDelta {
			b := EdgeCell{zone, a.X + dd.dx, a.Y + dd.dy, a.L + dd.dl}
			ob, ok := final[b]
			if !ok || (oa.member && ob.member) || intended[[2]EdgeCell{a, b}] {
				continue // nothing there, two of the set (as before), or the stretched passage
			}
			if walled[[2]any{oa.before, dir}] || walled[[2]any{ob.before, oppositeDir[dir]}] {
				continue
			}
			if RoomsConnect(oa.ch, oa.edirs, ob.ch, ob.edirs, dir) {
				out = append(out, a, b)
			}
		}
	}
	sortCells(out)
	return uniqueCells(out)
}

// copyDeathTrapMarks keeps every step guarded that led into a death-trap mark
// on an EMPTY cell (DT or a safety condition). Such a mark stays or goes by
// the zone-move rule (annotationsCarriedWith), so after the shift a moved
// room's step can face an unmarked cell k away (the mark stayed), or a staying
// room's step can face the cell the mark left (the mark went). Each side gets
// a copy: one at the cell the moved room's step now faces, one left behind for
// the staying room. Steps are the ten directions (diagonals, up and down
// included), and a pipe cell counts as the end of a step through its run. A
// copy is skipped where the cell will hold a room or a corridor cell (the
// step lands in it). Where an annotation already stands, its death-trap
// fields are raised to at least the mark's strength (strongerDT) and the rest
// of it is left alone; undo puts the prior fields back. A condition alone
// guards nothing and is not copied. It refuses nothing (nil).
func (p *shiftPlan) copyDeathTrapMarks(d shiftData, roomAt map[EdgeCell]*Room, staysAnno map[EdgeCell]bool,
	finalRoom func(EdgeCell) bool, pipeSet map[EdgeCell]bool, shift func(EdgeCell) EdgeCell, inRange func(EdgeCell) bool) []EdgeCell {
	zone := p.zone
	moving := make(map[int64]bool, len(p.annos))
	final := map[EdgeCell]RoomAnnotation{}
	for _, a := range p.annos {
		moving[a.ID] = true
		final[shift(EdgeCell{zone, a.X, a.Y, a.L})] = a
	}
	for _, a := range d.annotations {
		if c := (EdgeCell{zone, a.X, a.Y, a.L}); !moving[a.ID] && staysAnno[c] {
			final[c] = a
		}
	}
	// Whether a step of the wanted side ends on c, as the step guard
	// (StepTargetsOn) computes it for every step, exit or no exit: from a room
	// beside c, or from a room whose step runs through straight pipe cells
	// (of any axis) to the cell beside c. The room and every pipe on the way
	// must be on the wanted side; a mixed path gets no copy here — the guard
	// check (GuardCheck) then refuses the shift if a guard is lost.
	stepper := func(c EdgeCell, wantMoved bool) bool {
		for _, dd := range dirDelta {
			back := EdgeCell{zone, c.X - dd.dx, c.Y - dd.dy, c.L - dd.dl}
			r := roomAt[back]
			same := true
			for i := 0; r != nil && r.Pipe && i < ShiftMaxPipeRun; i++ {
				same = same && p.inSet[back] == wantMoved
				back = EdgeCell{zone, back.X - dd.dx, back.Y - dd.dy, back.L - dd.dl}
				r = roomAt[back]
			}
			if r != nil && !r.Pipe && same && p.inSet[back] == wantMoved {
				return true
			}
		}
		return false
	}
	// The cells that get a mark: an inserted copy, or an existing row upgraded.
	type target struct {
		insert  *RoomAnnotation
		upgrade *dtUpgrade
	}
	targets := map[EdgeCell]*target{}
	var order []EdgeCell
	for _, a := range d.annotations {
		c := EdgeCell{zone, a.X, a.Y, a.L}
		if !a.DT || roomAt[c] != nil {
			continue // a condition alone guards nothing; marks on rooms go with them
		}
		var at EdgeCell
		if moving[a.ID] {
			if !stepper(c, false) {
				continue
			}
			at = c // the mark goes; the staying side's step keeps one here
		} else {
			if !stepper(c, true) {
				continue
			}
			at = shift(c) // the mark stays; the moved side's step gets one
		}
		if !inRange(at) || finalRoom(at) || pipeSet[at] {
			continue
		}
		tg := targets[at]
		if tg == nil {
			tg = &target{}
			targets[at] = tg
			order = append(order, at)
			if prev, ok := final[at]; ok {
				tg.upgrade = &dtUpgrade{id: prev.ID, dt: prev.DT, safeVar: prev.DTSafeVar, safeValue: prev.DTSafeValue,
					prev: ShiftDTMark{ID: prev.ID, PrevDT: prev.DT, PrevVar: prev.DTSafeVar, PrevValue: prev.DTSafeValue}}
			} else {
				tg.insert = &RoomAnnotation{MapSetID: a.MapSetID, Zone: zone, X: at.X, Y: at.Y, L: at.L,
					DT: a.DT, DTSafeVar: a.DTSafeVar, DTSafeValue: a.DTSafeValue, Author: a.Author, UpdatedAt: a.UpdatedAt}
				continue
			}
		}
		if tg.insert != nil {
			tg.insert.DT, tg.insert.DTSafeVar, tg.insert.DTSafeValue = strongerDT(tg.insert.DT, tg.insert.DTSafeVar, tg.insert.DTSafeValue, a.DT, a.DTSafeVar, a.DTSafeValue)
		} else {
			u := tg.upgrade
			u.dt, u.safeVar, u.safeValue = strongerDT(u.dt, u.safeVar, u.safeValue, a.DT, a.DTSafeVar, a.DTSafeValue)
		}
	}
	sort.Slice(order, func(i, j int) bool { return cellLess(order[i], order[j]) })
	for _, at := range order {
		tg := targets[at]
		switch {
		case tg.insert != nil:
			p.dtCopies = append(p.dtCopies, *tg.insert)
		case !sameDT(tg.upgrade.dt, tg.upgrade.safeVar, tg.upgrade.safeValue, tg.upgrade.prev.PrevDT, tg.upgrade.prev.PrevVar, tg.upgrade.prev.PrevValue):
			p.dtUpgrade = append(p.dtUpgrade, *tg.upgrade)
		default:
			continue // already at least as strong
		}
		p.public.DTCopies = append(p.public.DTCopies, zc(at))
	}
	return nil
}

// planShift computes a shift from the zone's data. It never writes. On a
// refusal the plan is filled as far as it got (the set, at least, once it is
// known) so a preview can still draw it.
func planShift(d shiftData, in ShiftRoomsInput, preview bool) (shiftPlan, error) {
	zone := in.Zone
	p := shiftPlan{zone: zone, inSet: map[EdgeCell]bool{}}
	p.public = ShiftRoomsPlan{Revision: d.revision, Zone: zone, Dir: in.Dir, Distance: in.Distance,
		Moved: []ZoneCoord{}, Pipes: []ZoneCoord{}, Passages: []ShiftPassage{}}
	roomAt := make(map[EdgeCell]*Room, len(d.rooms))
	for i := range d.rooms {
		r := &d.rooms[i]
		roomAt[EdgeCell{zone, r.X, r.Y, r.L}] = r
	}

	// The set.
	if in.From != nil {
		near := EdgeCell{zone, in.From.X, in.From.Y, in.From.L}
		far := near.step(in.Dir)
		if roomAt[near] == nil {
			return p, refusal(ErrShiftRoomMissing, "", near)
		}
		connected := false
		for _, e := range d.edges {
			if from, to, ok := shiftPassageRow(e, zone); ok && ((from == near && to == far) || (from == far && to == near)) {
				connected = true
				break
			}
		}
		if roomAt[far] == nil || !connected {
			return p, refusal(ErrShiftNoPassage, in.Dir, near)
		}
		set, err := shiftReachable(d, zone, near, far, in.Dir, roomAt)
		if errors.Is(err, ErrShiftLoop) && (preview || in.LineFallback) {
			set, err = beyondLine(roomAt, near, in.Dir), nil
			p.public.LineFallback = true
		}
		for c := range set {
			p.inSet[c] = true
		}
		if err != nil {
			p.fillMoved()
			return p, err
		}
	} else {
		var missing []EdgeCell
		for _, c := range in.Rooms {
			cell := EdgeCell{zone, c.X, c.Y, c.L}
			if roomAt[cell] == nil {
				missing = append(missing, cell)
				continue
			}
			p.inSet[cell] = true
		}
		if len(missing) > 0 {
			p.fillMoved()
			return p, refusal(ErrShiftRoomMissing, "", missing...)
		}
	}
	p.fillMoved()
	if len(p.moved) == 0 {
		return p, ErrShiftEmpty
	}
	if len(p.moved) > ShiftMaxRooms {
		return p, fmt.Errorf("%w (%d, at most %d)", ErrShiftTooMany, len(p.moved), ShiftMaxRooms)
	}

	unit := dirDelta[in.Dir]
	p.dx, p.dy = unit.dx*in.Distance, unit.dy*in.Distance
	shift := func(c EdgeCell) EdgeCell { return EdgeCell{c.Zone, c.X + p.dx, c.Y + p.dy, c.L} }
	inRange := func(c EdgeCell) bool {
		return c.X >= -ShiftCoordLimit && c.X <= ShiftCoordLimit && c.Y >= -ShiftCoordLimit && c.Y <= ShiftCoordLimit
	}

	// Range and destination cells.
	newRoom := make(map[EdgeCell]bool, len(p.moved))
	var outOfRange, occupied []EdgeCell
	for _, c := range p.moved {
		n := shift(c)
		newRoom[n] = true
		if !inRange(n) {
			outOfRange = append(outOfRange, n)
		}
		if roomAt[n] != nil && !p.inSet[n] {
			occupied = append(occupied, n)
		}
	}
	if len(outOfRange) > 0 {
		return p, refusal(ErrShiftRange, "", outOfRange...)
	}
	// A room after the shift: one that stays, or a moved room at its new cell.
	finalRoom := func(c EdgeCell) bool { return newRoom[c] || (roomAt[c] != nil && !p.inSet[c]) }

	// The boundary passages.
	back := oppositeDir[in.Dir]
	type pair struct{ stay, moved EdgeCell }
	stretched := map[pair]bool{}
	var pairs []pair
	var breaks, compresses, phrases []EdgeCell
	var breakDir, compressDir, phraseDir string
	for _, e := range d.edges {
		from, to, ok := shiftPassageRow(e, zone)
		if !ok || p.inSet[from] == p.inSet[to] || roomAt[from] == nil || roomAt[to] == nil {
			continue
		}
		m, s, dm := from, to, e.Dir
		if !p.inSet[from] {
			m, s, dm = to, from, oppositeDir[e.Dir]
		}
		switch dm {
		case back:
			if e.Kind == EdgeKindGrid && e.Phrase != "" {
				if len(phrases) == 0 {
					phraseDir = e.Dir
				}
				phrases = append(phrases, from)
			}
			k := pair{s, m}
			if !stretched[k] {
				stretched[k] = true
				pairs = append(pairs, k)
			}
		case in.Dir:
			if len(compresses) == 0 {
				compressDir = dm
			}
			compresses = append(compresses, m)
		default:
			if len(breaks) == 0 {
				breakDir = dm
			}
			breaks = append(breaks, m)
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return cellLess(pairs[i].stay, pairs[j].stay) })

	// The corridor cells of each stretched passage.
	pipeSet := map[EdgeCell]bool{}
	var tooLong []EdgeCell
	for _, pr := range pairs {
		extended := false
		run := 0
		for c := pr.stay; roomAt[c] != nil && roomAt[c].Pipe && !p.inSet[c] && run <= ShiftMaxPipeRun; c = c.step(back) {
			run++
			extended = true
		}
		for c := pr.moved; p.inSet[c] && roomAt[c].Pipe && run <= ShiftMaxPipeRun; c = c.step(in.Dir) {
			run++
			extended = true
		}
		run += in.Distance
		if run > ShiftMaxPipeRun {
			tooLong = append(tooLong, pr.stay)
		}
		c := pr.stay
		for i := 0; i < in.Distance; i++ {
			c = c.step(in.Dir)
			if !inRange(c) {
				outOfRange = append(outOfRange, c)
			}
			if finalRoom(c) {
				occupied = append(occupied, c)
			}
			if !pipeSet[c] {
				pipeSet[c] = true
				p.pipes = append(p.pipes, c)
			}
		}
		p.public.Passages = append(p.public.Passages, ShiftPassage{Stay: zc(pr.stay), Moved: zc(pr.moved), Dir: in.Dir, Extended: extended})
	}
	for _, c := range p.pipes {
		p.public.Pipes = append(p.public.Pipes, zc(c))
	}
	if len(outOfRange) > 0 {
		return p, refusal(ErrShiftRange, "", outOfRange...)
	}
	// A passage the move cannot stretch says the set itself is wrong: say that
	// before which cells it would land on.
	if len(breaks) > 0 {
		return p, refusal(ErrShiftBreaks, breakDir, uniqueCells(breaks)...)
	}
	if len(compresses) > 0 {
		return p, refusal(ErrShiftCompresses, compressDir, uniqueCells(compresses)...)
	}
	if len(phrases) > 0 {
		return p, refusal(ErrShiftPhrase, phraseDir, uniqueCells(phrases)...)
	}
	if len(occupied) > 0 {
		return p, refusal(ErrShiftOccupied, "", uniqueCells(occupied)...)
	}
	if len(tooLong) > 0 {
		return p, refusal(ErrShiftPipeRun, in.Dir, tooLong...)
	}
	intended := map[[2]EdgeCell]bool{}
	for _, pr := range pairs {
		c := pr.stay
		for i := 0; i < in.Distance; i++ {
			next := c.step(in.Dir)
			intended[[2]EdgeCell{c, next}], intended[[2]EdgeCell{next, c}] = true, true
			c = next
		}
		m := shift(pr.moved)
		intended[[2]EdgeCell{c, m}], intended[[2]EdgeCell{m, c}] = true, true
	}
	if joined := p.newPassages(d, roomAt, pipeSet, intended, shift); len(joined) > 0 {
		return p, refusal(ErrShiftNewPassage, "", joined...)
	}

	// Overlays: what moves, and what would land on a cell that gets a room.
	gains := func(c EdgeCell) bool { return newRoom[c] || pipeSet[c] }
	p.annos = annotationsCarriedWith(d.annotations, zone, func(c EdgeCell) bool { return p.inSet[c] },
		func(c EdgeCell) bool { return roomAt[c] != nil })
	movingAnno := make(map[int64]bool, len(p.annos))
	for _, a := range p.annos {
		movingAnno[a.ID] = true
		if c := (EdgeCell{zone, a.X, a.Y, a.L}); !p.inSet[c] {
			p.emptyAnno = append(p.emptyAnno, a.ID)
		}
	}
	var overlay []EdgeCell
	staysAnno := map[EdgeCell]bool{}
	for _, a := range d.annotations {
		c := EdgeCell{zone, a.X, a.Y, a.L}
		if !movingAnno[a.ID] {
			staysAnno[c] = true
			if gains(c) {
				overlay = append(overlay, c)
			}
		}
	}
	for _, a := range p.annos {
		c := EdgeCell{zone, a.X, a.Y, a.L}
		n := shift(c)
		if !inRange(n) {
			return p, refusal(ErrShiftRange, "", n)
		}
		// A mark carried from an empty cell must not land on a room that stays
		// (it would silently become that room's) or on a corridor cell.
		if staysAnno[n] || (!p.inSet[c] && (finalRoom(n) || pipeSet[n])) {
			overlay = append(overlay, n)
		}
	}
	for _, r := range d.inhabitants {
		c := EdgeCell{zone, r.X, r.Y, r.L}
		if p.inSet[c] {
			p.inhabs = append(p.inhabs, r)
		} else if gains(c) {
			overlay = append(overlay, c)
		}
	}
	for _, l := range d.layouts {
		c := EdgeCell{zone, l.X, l.Y, l.L}
		if p.inSet[c] {
			p.layouts = append(p.layouts, l)
		} else if gains(c) {
			overlay = append(overlay, c)
		}
	}
	if len(overlay) > 0 {
		sortCells(overlay)
		return p, refusal(ErrShiftOverlay, "", uniqueCells(overlay)...)
	}
	if overlay = p.copyDeathTrapMarks(d, roomAt, staysAnno, finalRoom, pipeSet, shift, inRange); len(overlay) > 0 {
		sortCells(overlay)
		return p, refusal(ErrShiftOverlay, "", uniqueCells(overlay)...)
	}
	p.public.Annotations, p.public.Inhabitants, p.public.Layouts = len(p.annos), len(p.inhabs), len(p.layouts)

	// Presentation: no shifted room or corridor cell may be drawn over another
	// room (the explicit-placement rule, findDisplayCollision).
	final := make([]Room, 0, len(d.rooms)+len(p.pipes))
	changed := make(map[EdgeCell]bool, len(p.moved)+len(p.pipes))
	for _, r := range d.rooms {
		c := EdgeCell{zone, r.X, r.Y, r.L}
		if p.inSet[c] {
			n := shift(c)
			r.X, r.Y = n.X, n.Y
			changed[n] = true
		}
		final = append(final, r)
	}
	for _, c := range p.pipes {
		final = append(final, Room{Zone: zone, X: c.X, Y: c.Y, L: c.L})
		changed[c] = true
	}
	effective := make(map[EdgeCell]RoomLayout, len(d.layouts))
	for _, l := range d.layouts {
		c := EdgeCell{zone, l.X, l.Y, l.L}
		if p.inSet[c] {
			n := shift(c)
			l.X, l.Y = n.X, n.Y
			l.DisplayX, l.DisplayY = l.DisplayX+p.dx, l.DisplayY+p.dy
			c = n
		}
		effective[c] = l
	}
	if hit := findDisplayCollision(final, effective, changed); hit != nil {
		return p, refusal(ErrShiftDisplayCollision, "", hit.Room, hit.Occupant)
	}

	// The rows: what follows the set, the cells whose rows the write can touch,
	// and the undo image of those rows.
	cells := map[EdgeCell]bool{}
	addCell := func(c EdgeCell) {
		if !cells[c] {
			cells[c] = true
			p.cells = append(p.cells, c)
		}
	}
	recompute := map[EdgeCell]bool{}
	addRecompute := func(c EdgeCell) {
		if !recompute[c] {
			recompute[c] = true
			p.recompute = append(p.recompute, c)
		}
	}
	for _, c := range p.moved {
		addCell(c)
		addCell(shift(c))
		for _, n := range neighbourCells(c) {
			if !p.inSet[n] {
				// A boundary room: derived rows between it and its outside
				// neighbours, before and after, are re-derived.
				addRecompute(c)
				addRecompute(shift(c))
				break
			}
		}
	}
	for _, c := range p.pipes {
		addCell(c)
		addRecompute(c)
	}
	for _, c := range p.recompute {
		for _, n := range neighbourCells(c) {
			addCell(n)
		}
	}
	for _, e := range d.edges {
		from := e.From()
		to, hasTo := e.To()
		fromIn := from.Zone == zone && p.inSet[from]
		toIn := hasTo && to.Zone == zone && p.inSet[to]
		touches := (from.Zone == zone && cells[from]) || (hasTo && to.Zone == zone && cells[to])
		if touches {
			p.edges = append(p.edges, e)
		}
		if fromIn || toIn {
			p.moving = append(p.moving, shiftEdgeRow(e, fromIn, toIn, p.dx, p.dy))
			if e.Kind == EdgeKindSeam || (hasTo && to.Zone != from.Zone) {
				p.public.Portals++
			}
			continue
		}
		if from.Zone == zone && (newRoom[from] || pipeSet[from]) && roomAt[from] == nil {
			p.orphans = append(p.orphans, e.ID)
		}
	}
	return p, nil
}

func (p *shiftPlan) fillMoved() {
	p.moved = p.moved[:0]
	for c := range p.inSet {
		p.moved = append(p.moved, c)
	}
	sortCells(p.moved)
	p.public.Moved = make([]ZoneCoord, 0, len(p.moved))
	for _, c := range p.moved {
		p.public.Moved = append(p.public.Moved, zc(c))
	}
}

// shiftEdgeRow returns the row after the shift. An end in the set moves with
// its room: the source of every row, the exact target of a corridor, seam,
// portal or cross-zone contact. A grid row between grid neighbours with exactly
// one end in the set keeps its face — the cell it leaves and the direction — and
// is re-pointed at that face's new grid neighbour (the corridor cell a stretch
// puts there, or nothing): a grid row only ever joins grid neighbours.
func shiftEdgeRow(e MapEdge, fromIn, toIn bool, dx, dy int) MapEdge {
	from := e.From()
	to, hasTo := e.To()
	adjacentGrid := e.Kind == EdgeKindGrid && hasTo && to.Zone == from.Zone && to == from.step(e.Dir)
	if fromIn {
		e.FromX += dx
		e.FromY += dy
	}
	if !hasTo {
		return e
	}
	newTo := to
	if toIn {
		newTo = EdgeCell{to.Zone, to.X + dx, to.Y + dy, to.L}
	}
	if adjacentGrid && fromIn != toIn {
		newTo = e.From().step(e.Dir)
	}
	e.SetTo(&newTo)
	return e
}

// PreviewShiftRooms is the dry run: the plan, or the refusal with the plan as
// far as it got. Read-only; it never forks a frozen set.
func (s *Store) PreviewShiftRooms(mapSetID int64, input ShiftRoomsInput) (ShiftRoomsPlan, error) {
	in, err := NormalizeShiftRoomsShape(input)
	if err != nil {
		return ShiftRoomsPlan{}, err
	}
	// A read snapshot, then the guard check in memory: no write lock at all.
	prep, err := s.prepareShift(mapSetID, in, true)
	return prep.p.public, err
}

// applyShiftPlanTx writes a planned shift: rooms, rows, corridor cells,
// overlays, death-trap mark copies and counters. It returns the marks set.
func applyShiftPlanTx(tx *gorm.DB, mapSetID int64, in ShiftRoomsInput, p shiftPlan) ([]ShiftDTMark, error) {
	zone := in.Zone
	var err error
	// Rooms: through the temporary namespace, so no step meets a unique index.
	if err = moveRoomCellsTx(tx, mapSetID, zone, p.moved, p.dx, p.dy); err != nil {
		return nil, err
	}
	// Rows: the ones following the set and the orphans go; the followers come
	// back shifted, with their ids.
	drop := append([]int64(nil), p.orphans...)
	for _, e := range p.moving {
		drop = append(drop, e.ID)
	}
	if err = deleteEdgeIDsTx(tx, mapSetID, drop); err != nil {
		return nil, err
	}
	if len(p.moving) > 0 {
		if err = tx.CreateInBatches(append([]MapEdge(nil), p.moving...), 500).Error; err != nil {
			return nil, err
		}
	}
	// The corridor cells, exactly as the importer and TopoAddRoom write them.
	if len(p.pipes) > 0 {
		recordedAt := nowSQLiteTime()
		rows := make([]Room, 0, len(p.pipes))
		for _, c := range p.pipes {
			rows = append(rows, shiftPipeRoom(mapSetID, in, c, &recordedAt))
		}
		if err = tx.CreateInBatches(rows, 500).Error; err != nil {
			return nil, err
		}
	}
	// Derived rows around the boundary, the vacated cells and the corridor.
	if err = recomputeEdgesTx(tx, mapSetID, p.recompute, false); err != nil {
		return nil, err
	}
	// Overlays, by id, shifted.
	if len(p.annos) > 0 {
		ids := make([]int64, len(p.annos))
		rows := make([]RoomAnnotation, len(p.annos))
		for i, a := range p.annos {
			ids[i] = a.ID
			a.X, a.Y = a.X+p.dx, a.Y+p.dy
			rows[i] = a
		}
		if err = deleteByIDsTx(tx, &RoomAnnotation{}, mapSetID, ids); err != nil {
			return nil, err
		}
		if err = tx.CreateInBatches(rows, 500).Error; err != nil {
			return nil, err
		}
	}
	// Death-trap mark copies, after the annotations moved (an upgraded row may
	// be one that moved): inserted rows and raised fields, by id.
	var dtMarks []ShiftDTMark
	if len(p.dtCopies) > 0 {
		rows := append([]RoomAnnotation(nil), p.dtCopies...)
		for i := range rows {
			rows[i].MapSetID = mapSetID
		}
		if err = tx.CreateInBatches(rows, 500).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			dtMarks = append(dtMarks, ShiftDTMark{ID: r.ID, Inserted: true})
		}
	}
	for _, u := range p.dtUpgrade {
		if err = setAnnotationDTTx(tx, mapSetID, u.id, u.dt, u.safeVar, u.safeValue); err != nil {
			return nil, err
		}
		dtMarks = append(dtMarks, u.prev)
	}
	if len(p.inhabs) > 0 {
		ids := make([]int64, len(p.inhabs))
		rows := make([]RoomInhabitant, len(p.inhabs))
		for i, r := range p.inhabs {
			ids[i] = r.ID
			r.X, r.Y = r.X+p.dx, r.Y+p.dy
			rows[i] = r
		}
		if err = deleteByIDsTx(tx, &RoomInhabitant{}, mapSetID, ids); err != nil {
			return nil, err
		}
		if err = tx.CreateInBatches(rows, 500).Error; err != nil {
			return nil, err
		}
	}
	if err = shiftLayoutsTx(tx, mapSetID, zone, p.layouts, p.dx, p.dy); err != nil {
		return nil, err
	}
	// The set's counters change by the corridor cells only (no zone or seam
	// appears or goes), so they are adjusted rather than recounted: the undo
	// takes the same number back and leaves them exactly as they were.
	if err = addRoomCountTx(tx, mapSetID, len(p.pipes)); err != nil {
		return nil, err
	}
	return dtMarks, nil
}

// shiftTempZone is the namespace the moved rooms pass through inside the write:
// a control character no normalized zone name can hold, so it never meets a
// real room, and the destination cells are free when the rows arrive.
func shiftTempZone(zone string) string { return "\x00shift\x00" + zone }

// shiftRoomsWithSnapshotTx is the TopoShiftRooms arm. It runs inside
// ApplyTopologyOp's outer transaction, which owns the revision fence.
func (s *Store) shiftRoomsWithSnapshotTx(mapSetID int64, input ShiftRoomsInput) (before TopologyBefore, found bool, err error) {
	tx := s.db
	in, err := NormalizeShiftRoomsShape(input)
	if err != nil {
		return before, false, err
	}
	d, err := loadShiftDataTx(tx, mapSetID, in.Zone)
	if err != nil {
		return before, false, err
	}
	if in.ExpectedRevision != nil && d.revision != *in.ExpectedRevision {
		return before, false, fmt.Errorf("%w: expected %d, current %d", ErrShiftStaleRevision, *in.ExpectedRevision, d.revision)
	}
	var p shiftPlan
	if in.prepared != nil {
		// Planned and judged before the write lock: valid only for exactly the
		// zone it read. Under the lock nothing can change it until commit.
		if !reflect.DeepEqual(in.prepared.d, d) {
			return before, false, errShiftRaced
		}
		p = in.prepared.p
	} else {
		if p, err = planShift(d, in, false); err != nil {
			return before, false, err
		}
		if err = checkShiftGuard(in, d, p); err != nil {
			return before, false, err
		}
	}
	zone := in.Zone
	dtMarks, err := applyShiftPlanTx(tx, mapSetID, in, p)
	if err != nil {
		return before, false, err
	}

	sb := &ShiftBefore{Zone: zone, DX: p.dx, DY: p.dy, Edges: append([]MapEdge(nil), p.edges...), EmptyAnnotationIDs: p.emptyAnno, DTMarks: dtMarks}
	for _, c := range p.moved {
		sb.Moved = append(sb.Moved, zc(c))
	}
	for _, c := range p.pipes {
		sb.Pipes = append(sb.Pipes, zc(c))
	}
	for _, c := range p.cells {
		sb.Cells = append(sb.Cells, zc(c))
	}
	before.Shift = sb
	if in.Result != nil {
		*in.Result = p.public
		in.Result.Revision = d.revision + 1
	}
	return before, true, nil
}

func setAnnotationDTTx(tx *gorm.DB, mapSetID, id int64, dt bool, safeVar, safeValue *string) error {
	return tx.Model(&RoomAnnotation{}).Where("map_set_id=? AND id=?", mapSetID, id).
		UpdateColumns(map[string]any{"dt": dt, "dt_safe_var": safeVar, "dt_safe_value": safeValue}).Error
}

// restoreShiftDTMarksTx undoes copyDeathTrapMarks: each row gets its prior
// death-trap fields back; a row the shift inserted is deleted only when
// nothing else (a note, a hazard, a bookmark…) has been written on it since.
func restoreShiftDTMarksTx(tx *gorm.DB, mapSetID int64, marks []ShiftDTMark) error {
	for _, m := range marks {
		if err := setAnnotationDTTx(tx, mapSetID, m.ID, m.PrevDT, m.PrevVar, m.PrevValue); err != nil {
			return err
		}
		if !m.Inserted {
			continue
		}
		var a RoomAnnotation
		err := tx.Where("map_set_id=? AND id=?", mapSetID, m.ID).First(&a).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !a.DT && a.DTSafeVar == nil && a.Hazard == "" && a.Note == "" && a.BattleLog == "" && a.Strategy == "" && !a.Favorite {
			if err := tx.Where("map_set_id=? AND id=?", mapSetID, m.ID).Delete(&RoomAnnotation{}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func addRoomCountTx(tx *gorm.DB, mapSetID int64, n int) error {
	if n == 0 {
		return nil
	}
	return tx.Exec(`UPDATE map_sets SET room_count=room_count+? WHERE id=?`, n, mapSetID).Error
}

// moveRoomCellsTx moves the rooms at cells of zone by (dx,dy) in two steps
// through shiftTempZone: one UPDATE shifting a run in place would meet the
// coordinate's unique index halfway.
func moveRoomCellsTx(tx *gorm.DB, mapSetID int64, zone string, cells []EdgeCell, dx, dy int) error {
	if len(cells) == 0 {
		return nil
	}
	rooms := make([]Room, len(cells))
	for i, c := range cells {
		rooms[i] = Room{X: c.X, Y: c.Y, L: c.L}
	}
	if err := prepareZoneSelectionTx(tx, rooms); err != nil {
		return err
	}
	temp := shiftTempZone(zone)
	res := tx.Exec(`UPDATE rooms SET zone=?
		WHERE map_set_id=? AND zone=? AND EXISTS (
			SELECT 1 FROM zone_move_selected s WHERE s.x=rooms.x AND s.y=rooms.y AND s.l=rooms.l
		)`, temp, mapSetID, zone)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != int64(len(cells)) {
		return fmt.Errorf("shift rooms: %d of %d rooms found", res.RowsAffected, len(cells))
	}
	return tx.Exec(`UPDATE rooms SET zone=?, x=x+?, y=y+? WHERE map_set_id=? AND zone=?`, zone, dx, dy, mapSetID, temp).Error
}

func deleteEdgeIDsTx(tx *gorm.DB, mapSetID int64, ids []int64) error {
	return deleteByIDsTx(tx, &MapEdge{}, mapSetID, ids)
}

func deleteByIDsTx(tx *gorm.DB, model any, mapSetID int64, ids []int64) error {
	for start := 0; start < len(ids); start += 500 {
		end := min(start+500, len(ids))
		if err := tx.Where("map_set_id=? AND id IN ?", mapSetID, ids[start:end]).Delete(model).Error; err != nil {
			return err
		}
	}
	return nil
}

// shiftLayoutsTx replaces the given layout rows of zone with copies moved by
// (dx,dy), logical and display coordinates alike.
func shiftLayoutsTx(tx *gorm.DB, mapSetID int64, zone string, layouts []RoomLayout, dx, dy int) error {
	if len(layouts) == 0 {
		return nil
	}
	rows := make([]RoomLayout, len(layouts))
	for i, l := range layouts {
		if err := tx.Where("map_set_id=? AND zone=? AND x=? AND y=? AND l=?", mapSetID, zone, l.X, l.Y, l.L).Delete(&RoomLayout{}).Error; err != nil {
			return err
		}
		l.MapSetID = mapSetID
		l.X, l.Y = l.X+dx, l.Y+dy
		l.DisplayX, l.DisplayY = l.DisplayX+dx, l.DisplayY+dy
		rows[i] = l
	}
	return tx.CreateInBatches(rows, 500).Error
}

// restoreShiftBeforeUnfenced undoes one TopoShiftRooms: the corridor cells go,
// the rooms come back, the rows near them are made exactly what they were, and
// the overlays on the moved rooms — written before the shift or since — come
// back with them.
func (s *Store) restoreShiftBeforeUnfenced(mapSetID int64, b ShiftBefore) (bool, error) {
	if len(b.Moved) == 0 {
		return false, nil
	}
	zone := b.Zone
	err := s.db.Transaction(func(tx *gorm.DB) error {
		removed := 0
		for _, c := range b.Pipes {
			res := tx.Where("map_set_id=? AND zone=? AND x=? AND y=? AND l=? AND pipe=1", mapSetID, zone, c.X, c.Y, c.L).Delete(&Room{})
			if res.Error != nil {
				return res.Error
			}
			removed += int(res.RowsAffected)
		}
		now := make([]EdgeCell, len(b.Moved))
		newCell := make(map[EdgeCell]bool, len(b.Moved))
		for i, c := range b.Moved {
			now[i] = EdgeCell{zone, c.X + b.DX, c.Y + b.DY, c.L}
			newCell[now[i]] = true
		}
		if err := moveRoomCellsTx(tx, mapSetID, zone, now, -b.DX, -b.DY); err != nil {
			return err
		}
		// Every row with an end in the touched cells, as it is now, goes; the
		// recorded rows come back with their ids.
		cellSet := make(map[EdgeCell]bool, len(b.Cells))
		for _, c := range b.Cells {
			cellSet[EdgeCell{zone, c.X, c.Y, c.L}] = true
		}
		var current []MapEdge
		if err := tx.Where("map_set_id=? AND (from_zone=? OR to_zone=?)", mapSetID, zone, zone).Find(&current).Error; err != nil {
			return err
		}
		var drop []int64
		for _, e := range current {
			to, hasTo := e.To()
			if (e.FromZone == zone && cellSet[e.From()]) || (hasTo && to.Zone == zone && cellSet[to]) {
				drop = append(drop, e.ID)
			}
		}
		if err := deleteEdgeIDsTx(tx, mapSetID, drop); err != nil {
			return err
		}
		if len(b.Edges) > 0 {
			rows := append([]MapEdge(nil), b.Edges...)
			for i := range rows {
				rows[i].MapSetID = mapSetID
			}
			if err := tx.CreateInBatches(rows, 500).Error; err != nil {
				return err
			}
		}
		// The death-trap mark copies go first: one may sit where a mark that
		// went with the set returns.
		if err := restoreShiftDTMarksTx(tx, mapSetID, b.DTMarks); err != nil {
			return err
		}
		// Annotations on the moved rooms (whenever written) and the empty-cell
		// marks that went with them.
		var annos []RoomAnnotation
		if err := tx.Where("map_set_id=? AND zone=?", mapSetID, zone).Find(&annos).Error; err != nil {
			return err
		}
		emptyID := make(map[int64]bool, len(b.EmptyAnnotationIDs))
		for _, id := range b.EmptyAnnotationIDs {
			emptyID[id] = true
		}
		var back []RoomAnnotation
		backID := map[int64]bool{}
		for _, a := range annos {
			if newCell[EdgeCell{zone, a.X, a.Y, a.L}] || emptyID[a.ID] {
				back = append(back, a)
				backID[a.ID] = true
			}
		}
		if len(back) > 0 {
			occupied := map[EdgeCell]bool{}
			for _, a := range annos {
				if !backID[a.ID] {
					occupied[EdgeCell{zone, a.X, a.Y, a.L}] = true
				}
			}
			ids := make([]int64, len(back))
			for i := range back {
				ids[i] = back[i].ID
				back[i].X, back[i].Y = back[i].X-b.DX, back[i].Y-b.DY
				if c := (EdgeCell{zone, back[i].X, back[i].Y, back[i].L}); occupied[c] {
					return fmt.Errorf("cannot undo the shift: a note written since sits at %d,%d,%d where a moved room's note returns", c.X, c.Y, c.L)
				}
			}
			if err := deleteByIDsTx(tx, &RoomAnnotation{}, mapSetID, ids); err != nil {
				return err
			}
			if err := tx.CreateInBatches(back, 500).Error; err != nil {
				return err
			}
		}
		// Placements on the moved rooms.
		var inhabs []RoomInhabitant
		if err := tx.Where("map_set_id=? AND zone=?", mapSetID, zone).Find(&inhabs).Error; err != nil {
			return err
		}
		var moveBack []RoomInhabitant
		for _, r := range inhabs {
			if newCell[EdgeCell{zone, r.X, r.Y, r.L}] {
				r.X, r.Y = r.X-b.DX, r.Y-b.DY
				moveBack = append(moveBack, r)
			}
		}
		if len(moveBack) > 0 {
			ids := make([]int64, len(moveBack))
			for i := range moveBack {
				ids[i] = moveBack[i].ID
			}
			if err := deleteByIDsTx(tx, &RoomInhabitant{}, mapSetID, ids); err != nil {
				return err
			}
			if err := tx.CreateInBatches(moveBack, 500).Error; err != nil {
				return err
			}
		}
		// Layouts of the moved rooms.
		var layouts []RoomLayout
		if err := tx.Where("map_set_id=? AND zone=?", mapSetID, zone).Find(&layouts).Error; err != nil {
			return err
		}
		var moved []RoomLayout
		for _, l := range layouts {
			if newCell[EdgeCell{zone, l.X, l.Y, l.L}] {
				moved = append(moved, l)
			}
		}
		if err := shiftLayoutsTx(tx, mapSetID, zone, moved, -b.DX, -b.DY); err != nil {
			return err
		}
		return addRoomCountTx(tx, mapSetID, -removed)
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

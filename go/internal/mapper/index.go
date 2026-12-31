package mapper

import (
	"sort"
	"strings"
	"sync"

	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/storage"
)

// Coord is a room's grid key within the active set.
type Coord struct {
	Zone string `json:"zone"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	L    int    `json:"l"`
}

// IndexRoom is the tracker's view of one room, distilled from storage.Room. It
// keeps only what the state machine and BFS need, plus decoded direction lists.
type IndexRoom struct {
	Coord
	Tag          *int
	Hint         string
	Desc         string
	Exits        string
	EDirs        []string // canonical exit dir letters (door markers stripped)
	Doors        []string // door dir letters
	MutableExits []string // dirs explicitly allowed to appear/disappear without changing room identity
	Ch           int      // connectivity bitmask ChN..ChD
	IsDT         bool     // EFFECTIVE death-trap: nativeIsDT || annotation dt
	nativeIsDT   bool     // the room's own is_dt (from the map data), before overlay
	Pipe         bool
	ImageIndex   *int
	Fingerprint  string
	// Placeholder: a room placed by hand («Добавить комнату…», mud_room_add)
	// that no room text has confirmed yet (storage.Room.IsPlaceholder). It has
	// no description to compare, so the tracker accepts the block that arrives
	// on it by the predicted step instead of vetoing the step for lack of text.
	Placeholder bool
	// BriefFingerprint is the room's identity as a brief-mode block shows it:
	// name and exits only (BriefFingerprint()). A brief event is matched against
	// this, never against Fingerprint, so its missing description reads as
	// "unknown" rather than "must be empty".
	BriefFingerprint string
	// Vnum is the server's room number (Alter Aeon kxwt), 0 when the room is
	// known by its text only. Kx is what the server reported with it.
	Vnum int64
	Kx   *KxwtCoords

	// grid holds this room's MATERIALIZED outgoing grid edges, indexed by dirOrder
	// position (== chBitOrder bit), nil where there is no edge. One entry = one
	// stored directed row; the way back is the neighbour's own row.
	grid [10]*Edge
	// seams holds this room's materialized seam edges in imported occurrence order (the
	// walk's neighbour order, and therefore BFS tie-breaking, must not change).
	seams []*Edge
}

// Edge is one materialized topology edge as the walk sees it — oriented AWAY from
// the room that carries it. To is nil when the edge leads nowhere known (a
// dangling exit or a dead seam): such an edge is recorded but not traversable.
type Edge struct {
	Kind   string // storage.EdgeKindGrid | storage.EdgeKindSeam
	Source string // storage.EdgeSource* — parsed / grid fallback / manual
	// Passable=false is a hand-drawn NEGATION: the row exists so that it OWNS the
	// face and the derivation cannot resurrect the edge on the next room write, but
	// there is no way through. The edge is kept in the index rather than dropped at
	// build time so consumers can SAY so (mud_look_map annotates the denied
	// direction) instead of a passage silently not being there; worldNeighbors is
	// what refuses to walk it.
	Passable   bool
	To         *Coord
	Command    string // seam: the MUD command as printed by the map
	TargetZone string // seam selector: logical target zone, even for a dead seam
	TargetTag  *int   // seam selector: nil when no valid tag was materialized
	seamOrder  int    // persisted source occurrence; keeps route tie-breaking stable

	// The hand-drawn attribute half of the row (migration 018), mirrored field for
	// field from storage.EdgeAttrs: what you must DO to take this edge (Phrase,
	// Door/Locked/OpenCmd) and whether the router may (NoRoute).
	//
	// Note the division of labour with Passable, which is easy to confuse:
	//   Passable=false  there is no way — neither the walk nor the TRACKER accepts it;
	//   NoRoute=true    there is a way and walking it is normal — the tracker treats
	//                   the step like any other — but FindPath will not plan it.
	// Nothing in the tracker reads NoRoute, and that is deliberate rather than an
	// oversight: it is a routing preference, not a fact about the world.
	storage.EdgeAttrs
}

// TopologyEdge is an immutable value snapshot of one outgoing materialized edge.
// It is deliberately a value (including the target/tag presence bits) so web read
// paths cannot mutate the live, frozen index while holding a tracker's map lock.
type TopologyEdge struct {
	Kind      string
	Source    string
	Direction string
	Passable  bool
	HasTarget bool
	Target    Coord

	// Seam selector. HasTargetTag distinguishes a real zero tag from SQL NULL.
	Command      string
	TargetZone   string
	HasTargetTag bool
	TargetTag    int
	SeamOrder    int

	Weight      float64
	Phrase      string
	Door        bool
	Locked      bool
	OpenCmd     string
	OpenDelayMS int
	NoRoute     bool
}

// Index is the in-memory index of the active map set. It is rebuilt (never
// mutated in place) on connect / active-set change / import affecting the active
// set, keeping it in sync with storage (AGENTS #2). It is read-only after build.
type Index struct {
	MapSetID int64
	// TopologyRevision is the storage revision at which this immutable index was
	// built.  Writers use it as a shared-set fence: a queued prediction made
	// against an older graph must not be committed after a peer edits the set.
	TopologyRevision int64
	// DTMarkSeq is the session's death-trap mark counter when the build began
	// reading storage (set by the session; see catchUpDTMarksLocked).
	DTMarkSeq uint64
	// hasDTRoom: some room is a native is_dt room (HasDeathTraps, once).
	dtRoomOnce sync.Once
	hasDTRoom  bool
	// passageCommands is PassageCommands' set, built once.
	passageOnce     sync.Once
	passageCommands map[string]struct{}
	byCoord         map[Coord]*IndexRoom
	byFP            map[string][]*IndexRoom         // fingerprint -> rooms (may collide)
	byBrief         map[string][]*IndexRoom         // BriefFingerprint -> rooms (name+exits twins collide)
	byTag           map[string]map[int][]*IndexRoom // zone -> tag -> rooms
	byVnum          map[int64]*IndexRoom            // server room number -> room (kxwt)
	rooms           []*IndexRoom
	// doorOpen is the SESSION's room-format profile template for opening a door the
	// map has no per-edge command for (ProfileSpec.DoorOpen). It sits on the index
	// because that is what the route reads, and it is set by the session — the same
	// in-place, mapMu-guarded mutation SetAnnotationDT uses, for the same reason: a
	// profile change must reach routing without discarding the player's position by
	// rebuilding the whole index.
	//
	// Empty is the normal state: only the builtin rmud profile ships a template, and
	// an index nobody told behaves exactly as it did before doors were markup.
	doorOpen string
	// moves is the SESSION's movement vocabulary (ProfileSpec.MoveCommands): a
	// route sends its StepCommand for each hop. Set like doorOpen, for the same
	// reason; nil reads as the default vocabulary.
	moves *MoveTable
	// dtAnno holds every coordinate whose room_annotations row carries dt, WITH
	// OR WITHOUT a room there. A room's own IsDT already folds it in; this set is
	// what lets an EMPTY coordinate (an unknown neighbour the player marked from
	// the cell menu) count as a death trap for the move guard and the route
	// target check. Mutated in place under mapMu, like IsDT (SetAnnotationDT).
	dtAnno map[Coord]bool
	// dtCond holds the safety conditions of death traps: the cell is not deadly
	// while the session variable equals the value. Keyed by coordinate like
	// dtAnno; a condition on a cell that is not a trap means nothing. The index
	// only stores it: the session judges it with its live variables at decision
	// time (DeadlyAt, FindPathWith), so a variable change never rebuilds the
	// index. Mutated in place under mapMu (SetDTCondition).
	dtCond map[Coord]DTCondition
	// knowledge holds the hazard and strategy of the cells that have one
	// (room_annotations), for route warnings and a walk's stop before a
	// hazard. Keyed like dtAnno, with or without a room; never read by routing.
	// Mutated in place under mapMu (SetKnowledge).
	knowledge map[Coord]CellKnowledge
}

// DTCondition is a death trap's safety condition: the trap is not deadly while
// the session variable Var equals Value. Variables are strings and compare
// exactly; an unset variable never matches.
type DTCondition struct {
	Var   string
	Value string
}

// VarLookup reads the current value of a session variable.
type VarLookup func(name string) (string, bool)

// Holds reports whether the condition holds under vars. With no variables
// (nil) a condition never holds: the trap is deadly.
func (c DTCondition) Holds(vars VarLookup) bool {
	if vars == nil || c.Var == "" {
		return false
	}
	v, ok := vars(c.Var)
	return ok && v == c.Value
}

// SetMoves points the index at the session's movement vocabulary. The owning
// session must hold mapMu (the index is otherwise read-only after build).
func (idx *Index) SetMoves(moves *MoveTable) {
	if idx == nil {
		return
	}
	idx.moves = moves
}

// stepCommand is the command a route sends for one hop in a direction.
func (idx *Index) stepCommand(dir string) string {
	return idx.moves.StepCommand(dir)
}

// SetDoorOpenTemplate points the index at the session's profile door template. The
// owning session must hold mapMu (the index is otherwise read-only after build).
func (idx *Index) SetDoorOpenTemplate(tmpl string) {
	if idx == nil {
		return
	}
	idx.doorOpen = tmpl
}

// DoorOpenTemplate returns the template a route will fall back to, for callers that
// need to TELL the user what will be sent (the MCP report, the map pane's editor).
func (idx *Index) DoorOpenTemplate() string {
	if idx == nil {
		return ""
	}
	return idx.doorOpen
}

// chBitOrder maps a direction letter to its Ch bitmask bit (ChN..ChD => 0..5,
// then the diagonals NE NW SE SW => 6..9, which no imported map sets). It is
// the dirOrder position, and grid is indexed by it.
var chBitOrder = map[string]int{"N": 0, "S": 1, "E": 2, "W": 3, "U": 4, "D": 5, "NE": 6, "NW": 7, "SE": 8, "SW": 9}

// HasCh reports whether the connectivity bitmask has a mapped edge in dir.
func (r *IndexRoom) HasCh(dir string) bool {
	bit, ok := chBitOrder[dir]
	if !ok {
		return false
	}
	return r.Ch&(1<<bit) != 0
}

// GridEdge returns the room's MATERIALIZED outgoing grid edge in dir, or nil when
// the graph holds none. It is how a reader tells the stored topology apart from
// the room's printed exits line: a hand-drawn hidden exit is an edge with no
// matching exit letter, and a hand-drawn negation is an exit letter with an
// impassable edge. Both are invisible to anything that reads EDirs alone.
func (r *IndexRoom) GridEdge(dir string) *Edge {
	bit, ok := chBitOrder[dir]
	if !ok {
		return nil
	}
	return r.grid[bit]
}

// HasExplicitExits reports whether the room carries authoritative connectivity
// data (ch bits or an edirs list). A room with neither is "permissive" — its
// exits are unknown and it only participates in the grid fallback.
func (r *IndexRoom) HasExplicitExits() bool {
	return storage.RoomHasExplicitExits(r.Ch, r.EDirs)
}

// ExitsInDir reports whether the room has a real exit in dir, using the
// AUTHORITATIVE connectivity data (ch over edirs; a room with neither is
// permissive). See storage.RoomExitsInDir for the full priority contract.
func (r *IndexRoom) ExitsInDir(dir string) bool {
	return storage.RoomExitsInDir(r.Ch, r.EDirs, dir)
}

// ConnectsTo reports whether there is a real edge from this room toward a
// grid-adjacent neighbor in direction dir. See storage.RoomsConnect for the rule.
//
// SINCE EDGE MATERIALIZATION THE WALK NO LONGER CALLS THIS. Edges
// are stored rows now, and worldNeighbors reads them off the index. What this rule
// remained is the DEFINITION of the edge set — storage.DeriveEdges is what import,
// the startup backfill and every topology write run to produce those rows — so
// collapsing it into a lookup would have deleted the definition and left only its
// output. It is kept exported here because two non-walk callers ask the same
// question directly: the UI record-room preview (web/mapper.go — "which neighbours
// would this write touch, and do they back-link?") and the corpus route invariant,
// which validates emitted routes against the rule rather than against the table
// they were computed from. Both want the rule, not the rows.
func (r *IndexRoom) ConnectsTo(dir string, nb *IndexRoom) bool {
	return storage.RoomsConnect(r.Ch, r.EDirs, nb.Ch, nb.EDirs, dir)
}

// BuildIndexWithEdges builds an Index from a set's rooms and its MATERIALIZED
// map_edges rows — the production path. The runtime never queries
// topology per step: the rows are read once, folded onto the rooms here, and the
// walk then only follows pointers, exactly as it followed grid deltas before.
func BuildIndexWithEdges(mapSetID int64, rooms []storage.Room, edges []storage.MapEdge) *Index {
	idx := buildRoomIndex(mapSetID, rooms)
	idx.attachEdges(edges)
	return idx
}

// buildRoomIndex builds the room half of the index (coord/fingerprint/tag maps).
// A stored fingerprint is derived cache data, not room identity authority. Always
// recompute it from the raw fields via the shared mapimport function so a host
// upgrade that tightens normalization can immediately match existing SQLite rows
// without a destructive data migration.
func buildRoomIndex(mapSetID int64, rooms []storage.Room) *Index {
	idx := &Index{
		MapSetID: mapSetID,
		byCoord:  make(map[Coord]*IndexRoom, len(rooms)),
		byFP:     make(map[string][]*IndexRoom),
		byBrief:  make(map[string][]*IndexRoom),
		byTag:    make(map[string]map[int][]*IndexRoom),
		rooms:    make([]*IndexRoom, 0, len(rooms)),
	}
	for i := range rooms {
		r := &rooms[i]
		fp := roomFingerprints.fingerprint(r.Hint, r.Desc, r.Exits)
		ir := &IndexRoom{
			Coord:        Coord{Zone: r.Zone, X: r.X, Y: r.Y, L: r.L},
			Tag:          r.Tag,
			Hint:         r.Hint,
			Desc:         r.Desc,
			Exits:        r.Exits,
			EDirs:        decodeDirs(r.EDirs),
			Doors:        decodeDirs(r.Doors),
			MutableExits: decodeDirs(r.MutableExits),
			Ch:           r.Ch,
			IsDT:         r.IsDT,
			nativeIsDT:   r.IsDT,
			Pipe:         r.Pipe,
			ImageIndex:   r.ImageIndex,
			Fingerprint:  fp,
			Placeholder:  r.IsPlaceholder(),
		}
		if r.Vnum != nil && *r.Vnum > 0 {
			ir.Vnum = *r.Vnum
			ir.Kx = kxwtCoordsOf(r)
			if idx.byVnum == nil {
				idx.byVnum = make(map[int64]*IndexRoom)
			}
			idx.byVnum[ir.Vnum] = ir
		}
		ir.BriefFingerprint = briefPrefix + roomFingerprints.fingerprint(r.Hint, "", r.Exits)
		idx.byCoord[ir.Coord] = ir
		// A placeholder's text is only what the player typed: no resync or
		// search key (see placeholderLanding).
		if !ir.Placeholder {
			idx.byFP[fp] = append(idx.byFP[fp], ir)
			idx.byBrief[ir.BriefFingerprint] = append(idx.byBrief[ir.BriefFingerprint], ir)
		}
		if ir.Tag != nil {
			zm := idx.byTag[ir.Zone]
			if zm == nil {
				zm = make(map[int][]*IndexRoom)
				idx.byTag[ir.Zone] = zm
			}
			zm[*ir.Tag] = append(zm[*ir.Tag], ir)
		}
		idx.rooms = append(idx.rooms, ir)
	}
	return idx
}

// KxwtCoords is the area and position the server reported for a room
// (storage.Room.KxArea, KxX…); HasPos is false when it reported none.
type KxwtCoords struct {
	Area    int64
	X, Y, Z int
	Plane   int
	HasPos  bool
}

func kxwtCoordsOf(r *storage.Room) *KxwtCoords {
	c := &KxwtCoords{}
	if r.KxArea != nil {
		c.Area = *r.KxArea
	}
	if r.KxX != nil && r.KxY != nil && r.KxZ != nil {
		c.X, c.Y, c.Z, c.HasPos = *r.KxX, *r.KxY, *r.KxZ, true
	}
	if r.KxPlane != nil {
		c.Plane = *r.KxPlane
	}
	return c
}

// RoomByVnum returns the room with this server room number, or nil.
func (idx *Index) RoomByVnum(vnum int64) *IndexRoom {
	if idx == nil || vnum <= 0 {
		return nil
	}
	return idx.byVnum[vnum]
}

// fingerprintMemo remembers mapimport.Fingerprint results across index builds.
// The index is rebuilt from SQLite after every topology write (each
// autorecorded step, each cell patch, undo) and once more in every other
// session on the same set, yet such a write changes one or two rooms: the
// fingerprint, NFC normalization and all, is otherwise recomputed for some 8k
// unchanged rooms each time, about 220 ms of CPU on a real set. Fingerprint is
// a pure function of the three strings, so a hit is exactly the value a
// recomputation would return; the stored fingerprint column is still never
// trusted. The memo holds at most fingerprintMemoMax entries and simply starts
// over when full.
type fingerprintMemo struct {
	mu sync.Mutex
	m  map[fingerprintKey]string
}

type fingerprintKey struct{ hint, desc, exits string }

const fingerprintMemoMax = 1 << 15

var roomFingerprints fingerprintMemo

func (f *fingerprintMemo) fingerprint(hint, desc, exits string) string {
	key := fingerprintKey{hint, desc, exits}
	f.mu.Lock()
	fp, ok := f.m[key]
	f.mu.Unlock()
	if ok {
		return fp
	}
	fp = mapimport.Fingerprint(hint, desc, exits)
	f.mu.Lock()
	if f.m == nil || len(f.m) >= fingerprintMemoMax {
		f.m = make(map[fingerprintKey]string)
	}
	f.m[key] = fp
	f.mu.Unlock()
	return fp
}

// attachEdges folds the materialized edge rows onto the rooms they leave. Rows are
// DIRECTED — one traversal each — so a row attaches to exactly one room, under the
// direction it is walked in; the reverse traversal is its own row, attached to the
// room on the other side. Seam rows attach in persisted occurrence order,
// because BFS tie-breaking depends on neighbour order. A row whose source room is
// not in this index (a stale row) is ignored.
//
// The Edge and Coord values are carved out of two backing arrays rather than
// allocated per row: a live set is ~19k rows, and this runs on every reconnect and
// after every topology write.
func (idx *Index) attachEdges(edges []storage.MapEdge) {
	// A manual seam owns its semantic transition just as a manual grid row owns a
	// face. Storage normally removes the parsed twin before this point, but keep
	// the runtime defensive for older or hand-edited databases: otherwise a stale
	// parsed row could silently bypass a manual no_route mark.
	manualSeams := make(map[seamIdentity]struct{})
	for i := range edges {
		e := &edges[i]
		if e.Kind == storage.EdgeKindSeam && e.Source == storage.EdgeSourceManual {
			if k, ok := seamIdentityOf(*e); ok {
				manualSeams[k] = struct{}{}
			}
		}
	}
	pool := make([]Edge, len(edges))
	coords := make([]Coord, len(edges))
	tags := make([]int, len(edges))
	for i := range edges {
		e := &edges[i]
		fr := idx.byCoord[Coord{e.FromZone, e.FromX, e.FromY, e.FromL}]
		if fr == nil {
			continue
		}
		var to *Coord
		if c, ok := e.To(); ok {
			coords[i] = Coord{c.Zone, c.X, c.Y, c.L}
			to = &coords[i]
		}
		ie := &pool[i]
		ie.Kind, ie.Source, ie.Passable, ie.To, ie.Command = e.Kind, e.Source, e.Passable, to, e.Command
		ie.EdgeAttrs = e.EdgeAttrs
		if e.Kind == storage.EdgeKindSeam {
			if e.Source != storage.EdgeSourceManual {
				if k, ok := seamIdentityOf(*e); ok {
					if _, shadowed := manualSeams[k]; shadowed {
						continue
					}
				}
			}
			ie.Command, ie.TargetZone = e.Command, e.TargetZone
			if e.TargetTag != nil {
				tags[i] = *e.TargetTag
				ie.TargetTag = &tags[i]
			}
			ie.seamOrder = e.SeamOrder
			// Equal values are legacy rows written before seam_order; stable insertion
			// retains ListMapEdges' id order for that compatibility case.
			at := len(fr.seams)
			for at > 0 && fr.seams[at-1].seamOrder > ie.seamOrder {
				at--
			}
			fr.seams = append(fr.seams, nil)
			copy(fr.seams[at+1:], fr.seams[at:])
			fr.seams[at] = ie
			continue
		}
		bit, ok := chBitOrder[e.Dir]
		if !ok {
			continue
		}
		fr.grid[bit] = ie
	}
}

type seamIdentity struct {
	from    Coord
	zone    string
	tag     int
	command string
	order   int
}

func seamIdentityOf(e storage.MapEdge) (seamIdentity, bool) {
	if e.TargetTag == nil || e.TargetZone == "" {
		return seamIdentity{}, false
	}
	return seamIdentity{
		from:    Coord{Zone: e.FromZone, X: e.FromX, Y: e.FromY, L: e.FromL},
		zone:    e.TargetZone,
		tag:     *e.TargetTag,
		command: e.Command,
		order:   e.SeamOrder,
	}, true
}

// ApplyAnnotationDT augments the index's effective is_dt with DT flags carried by
// room_annotations (a DT annotation augments rooms.is_dt). It ORs the
// annotation DT onto the matching IndexRoom's native is_dt so the EXISTING
// consumers — mud_path's DT-refusal (FindPath/worldNeighbors read IndexRoom.IsDT)
// and mud_look_map's DT display — pick it up automatically, with no separate DT
// lookup path. Annotation DT can only ADD a death trap (true), never clear a
// native one. A coord with no matching room has no room to flag, but it is
// remembered (DeathTrapAt): the move guard refuses a step into it and a route
// may not target it. Routing never enters a cell without a room anyway. Call
// once after BuildIndex on the full DT-coord set.
func (idx *Index) ApplyAnnotationDT(dtCoords []Coord) {
	if idx == nil {
		return
	}
	for _, c := range dtCoords {
		if idx.dtAnno == nil {
			idx.dtAnno = make(map[Coord]bool)
		}
		idx.dtAnno[c] = true
		if r := idx.byCoord[c]; r != nil {
			r.IsDT = true // native || true; every coord here carries annotation dt
		}
	}
}

// SetAnnotationDT recomputes ONE cell's effective is_dt in place from its native
// is_dt OR'd with the given annotation DT flag — no rebuild. This is the seam for
// a single DT-touching annotate: it handles both dt:true (add the trap) and
// dt:false (drop back to the native value) without disturbing the tracker's
// position, confidence, or pending queue. A coord with no matching room only
// updates the DeathTrapAt set (a marked unknown cell). The owning session must hold
// mapMu while calling this (the index is otherwise read-only after build).
func (idx *Index) SetAnnotationDT(c Coord, annoDT bool) {
	if idx == nil {
		return
	}
	if annoDT {
		if idx.dtAnno == nil {
			idx.dtAnno = make(map[Coord]bool)
		}
		idx.dtAnno[c] = true
	} else {
		delete(idx.dtAnno, c)
	}
	if r := idx.byCoord[c]; r != nil {
		r.IsDT = r.nativeIsDT || annoDT
	}
}

// ApplyDTConditions installs the safety conditions read from room_annotations at
// build time. Call once after BuildIndex, like ApplyAnnotationDT.
func (idx *Index) ApplyDTConditions(conds map[Coord]DTCondition) {
	if idx == nil {
		return
	}
	for c, cond := range conds {
		idx.SetDTCondition(c, &cond)
	}
}

// SetDTCondition sets (cond != nil) or clears one coordinate's safety condition
// in place. The owning session must hold mapMu.
func (idx *Index) SetDTCondition(c Coord, cond *DTCondition) {
	if idx == nil {
		return
	}
	if cond == nil || cond.Var == "" {
		delete(idx.dtCond, c)
		return
	}
	if idx.dtCond == nil {
		idx.dtCond = make(map[Coord]DTCondition)
	}
	idx.dtCond[c] = *cond
}

// DTConditionAt returns the safety condition of the death trap at c. A cell
// that is not a death trap has none, whatever is stored for it.
func (idx *Index) DTConditionAt(c Coord) (DTCondition, bool) {
	if idx == nil || !idx.DeathTrapAt(c) {
		return DTCondition{}, false
	}
	cond, ok := idx.dtCond[c]
	return cond, ok
}

// DTConditionVars returns the names of the variables the stored safety
// conditions read (nil when there are none).
func (idx *Index) DTConditionVars() map[string]struct{} {
	if idx == nil || len(idx.dtCond) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(idx.dtCond))
	for _, cond := range idx.dtCond {
		out[cond.Var] = struct{}{}
	}
	return out
}

// StoredDTCondition returns the condition stored for c, whether or not c is a
// death trap right now.
func (idx *Index) StoredDTCondition(c Coord) (DTCondition, bool) {
	if idx == nil {
		return DTCondition{}, false
	}
	cond, ok := idx.dtCond[c]
	return cond, ok
}

// DeadlyAt is the conditional DeathTrapAt: a death trap whose safety condition
// does not hold under vars right now. The move guard, routing and the walk ask
// this with the session's live variables.
func (idx *Index) DeadlyAt(c Coord, vars VarLookup) bool {
	if !idx.DeathTrapAt(c) {
		return false
	}
	cond, ok := idx.dtCond[c]
	return !ok || !cond.Holds(vars)
}

// SafeTrapAt reports a death trap whose safety condition holds under vars right
// now: not deadly at this moment, but deadly again once the condition fails.
func (idx *Index) SafeTrapAt(c Coord, vars VarLookup) bool {
	return idx.DeathTrapAt(c) && !idx.DeadlyAt(c, vars)
}

// roomDeadly is DeadlyAt for a room already looked up.
func (idx *Index) roomDeadly(r *IndexRoom, vars VarLookup) bool {
	if r == nil || !r.IsDT {
		return false
	}
	cond, ok := idx.dtCond[r.Coord]
	return !ok || !cond.Holds(vars)
}

// DeathTrapAt reports the EFFECTIVE death-trap state of one coordinate: the
// room's own is_dt, or a dt annotation on it — including an annotation on a
// coordinate with no room (an unknown cell the player marked). The move guard
// and the route target check ask this; routing itself never enters a cell
// without a room, so an empty marked cell needs no further routing rule.
func (idx *Index) DeathTrapAt(c Coord) bool {
	if idx == nil {
		return false
	}
	if r := idx.byCoord[c]; r != nil && r.IsDT {
		return true
	}
	return idx.dtAnno[c]
}

// HasDeathTraps reports whether any cell of the index is an effective death
// trap: a native is_dt room or a dt annotation. A conditional trap counts,
// whether or not its condition holds right now: the guard must ask.
func (idx *Index) HasDeathTraps() bool {
	if idx == nil {
		return false
	}
	if len(idx.dtAnno) > 0 {
		return true
	}
	// is_dt is a room's own column and never changes after the build; dt
	// annotations live in dtAnno, whose length is the live answer for them.
	idx.dtRoomOnce.Do(func() {
		for _, r := range idx.rooms {
			if r.IsDT {
				idx.hasDTRoom = true
				return
			}
		}
	})
	return idx.hasDTRoom
}

// decodeDirs decodes a JSON string array column into a slice; "" / bad => nil.
// It delegates to the storage decoder rather than keeping a local one: the same
// columns are decoded there when edges are materialized, and the two MUST agree.
// The local copy this replaces ignored escaping — harmless for direction letters,
// Import seam drafts hold arbitrary MUD text, so one quote in a zone name would have
// split a room's seams from the seam rows derived out of them.
func decodeDirs(jsonArr string) []string {
	return storage.DecodeJSONStrArray(strings.TrimSpace(jsonArr))
}

// Room returns the room at a coord, or nil.
func (idx *Index) Room(c Coord) *IndexRoom { return idx.byCoord[c] }

// RoomCount returns the number of rooms in the index.
func (idx *Index) RoomCount() int {
	if idx == nil {
		return 0
	}
	return len(idx.rooms)
}

// Rooms returns all rooms (read-only).
func (idx *Index) Rooms() []*IndexRoom { return idx.rooms }

// PassageCommands is every command string, lower-cased and trimmed, that names
// a passage in this index without being a direction word: a seam's command, a
// corridor's exact command and any edge's traversal phrase. The session keeps
// it as a lock-free pre-filter, so the death-trap guard asks the tracker
// (CommandTargets, under the map lock) only about a command that can be one.
// Built once per index; the index's edges never change after build.
func (idx *Index) PassageCommands() map[string]struct{} {
	idx.passageOnce.Do(func() {
		set := map[string]struct{}{}
		add := func(text string) {
			if text = strings.ToLower(strings.TrimSpace(text)); text != "" {
				set[text] = struct{}{}
			}
		}
		for _, r := range idx.rooms {
			for _, e := range r.seams {
				if e != nil {
					add(e.Command)
					add(e.Phrase)
				}
			}
			for _, e := range r.grid {
				if e == nil {
					continue
				}
				add(e.Phrase)
				if e.Kind == storage.EdgeKindCorridor {
					add(e.Command)
				}
			}
		}
		idx.passageCommands = set
	})
	return idx.passageCommands
}

// HasZone reports whether any room of the index is in zone.
func (idx *Index) HasZone(zone string) bool {
	_, ok := idx.byTag[zone]
	if ok {
		return true
	}
	for _, r := range idx.rooms {
		if r.Zone == zone {
			return true
		}
	}
	return false
}

// OutgoingTopology returns a stable, copy-only snapshot of every outgoing grid
// and seam edge. Grid edges are N,S,E,W,U,D; seams follow persisted source order.
// It never consults raw importer data.
func (r *IndexRoom) OutgoingTopology() []TopologyEdge {
	if r == nil {
		return nil
	}
	out := make([]TopologyEdge, 0, len(r.grid)+len(r.seams))
	for i, dir := range dirOrder {
		if e := r.grid[i]; e != nil {
			out = append(out, topologyEdgeSnapshot(e, dir))
		}
	}
	type orderedSeam struct {
		edge  TopologyEdge
		order int
	}
	seams := make([]orderedSeam, 0, len(r.seams))
	for _, e := range r.seams {
		seams = append(seams, orderedSeam{edge: topologyEdgeSnapshot(e, ""), order: e.seamOrder})
	}
	sort.SliceStable(seams, func(i, j int) bool { return seams[i].order < seams[j].order })
	for _, s := range seams {
		out = append(out, s.edge)
	}
	return out
}

func topologyEdgeSnapshot(e *Edge, direction string) TopologyEdge {
	v := TopologyEdge{
		Kind: e.Kind, Source: e.Source, Direction: direction, Passable: e.Passable,
		Command: e.Command, TargetZone: e.TargetZone, SeamOrder: e.seamOrder,
		Weight: e.EffectiveWeight(), Phrase: e.Phrase, Door: e.Door, Locked: e.Locked,
		OpenCmd: e.OpenCmd, OpenDelayMS: e.OpenDelayMS, NoRoute: e.NoRoute,
	}
	if e.To != nil {
		v.HasTarget, v.Target = true, *e.To
	}
	if e.TargetTag != nil {
		v.HasTargetTag, v.TargetTag = true, *e.TargetTag
	}
	return v
}

// resolveFingerprint returns the room a fingerprint uniquely resolves to during
// automatic resync: unique fingerprint => that room; a non-unique
// fingerprint never auto-resolves here (the caller's desc/exits uniqueness is
// already folded into the fingerprint, so a collision means genuine ambiguity).
func (idx *Index) resolveFingerprint(fp string) *IndexRoom {
	rooms := idx.roomsWithKey(fp)
	if len(rooms) == 1 {
		return rooms[0]
	}
	return nil
}

// briefPrefix keeps brief keys (name + exits) in their own namespace: a room
// stored with an empty description has a full fingerprint equal to the bare
// hash of its name and exits, and a full-mode block must keep matching only
// full fingerprints.
const briefPrefix = "brief:"

// BriefFingerprint is the identity key of a brief-mode block (RoomEvent.Brief):
// the normalized name and canonical exits, without a description.
func BriefFingerprint(hint, exits string) string {
	return briefPrefix + mapimport.Fingerprint(hint, "", exits)
}

// roomsWithKey returns the rooms carrying a match key: a brief key looks in the
// name+exits index, anything else in the full-fingerprint index.
func (idx *Index) roomsWithKey(key string) []*IndexRoom {
	if strings.HasPrefix(key, briefPrefix) {
		return idx.byBrief[key]
	}
	return idx.byFP[key]
}

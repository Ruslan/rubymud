package mapper

import (
	"encoding/json"
	"strings"
	"testing"

	"rubymud/go/internal/storage"
)

// corpusRoom mirrors the reference rmud_index.json schema (ch/edirs/doors/
// automaps are string lists there; ch is converted to our bitmask on load).
type corpusRoom struct {
	Zone     string   `json:"zone"`
	Tag      *int     `json:"tag"`
	Hint     string   `json:"hint"`
	Desc     string   `json:"desc"`
	Exits    string   `json:"exits"`
	EDirs    []string `json:"edirs"`
	Doors    []string `json:"doors"`
	Ch       []string `json:"ch"`
	X        int      `json:"x"`
	Y        int      `json:"y"`
	L        int      `json:"l"`
	IsDT     bool     `json:"is_dt"`
	Pipe     bool     `json:"pipe"`
	Automaps []string `json:"automaps"`
}

// loadCorpus loads the reference corpus (offline golden) as an *Index, or
// t.Skips when the private artifact is absent (it is gitignored / not in CI).
func loadCorpus(t *testing.T) *Index {
	t.Helper()
	data := readMapperCorpus(t)
	var crooms []corpusRoom
	if err := json.Unmarshal(data, &crooms); err != nil {
		t.Fatalf("corpus json: %v", err)
	}
	rooms := make([]storage.Room, 0, len(crooms))
	drafts := make([]storage.LegacySeamDraft, 0)
	for _, cr := range crooms {
		room := storage.Room{
			Zone: cr.Zone, X: cr.X, Y: cr.Y, L: cr.L, Tag: cr.Tag,
			Hint: cr.Hint, Desc: cr.Desc, Exits: cr.Exits,
			EDirs: mustJSON(cr.EDirs),
			Doors: mustJSON(cr.Doors),
			Ch:    chListToMask(cr.Ch),
			IsDT:  cr.IsDT,
			Pipe:  cr.Pipe,
		}
		rooms = append(rooms, room)
		if len(cr.Automaps) != 0 {
			drafts = append(drafts, seamDraft(room, cr.Automaps...))
		}
	}
	return BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, drafts))
}

func mustJSON(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func chListToMask(list []string) int {
	mask := 0
	for _, d := range list {
		if bit, ok := chBitOrder[d]; ok {
			mask |= 1 << bit
		}
	}
	return mask
}

// The private corpus is real map data, so these goldens name its rooms by map
// tag and cell, never by their text. corpusTown is the zone of the corpus'
// harbour-gate hub (tag 2 at (0,-4,0)); the routes below all run inside it.
func corpusTown(t *testing.T, idx *Index) string {
	t.Helper()
	zone := ""
	for _, r := range idx.Rooms() {
		if r.Tag != nil && *r.Tag == 2 && r.Coord.X == 0 && r.Coord.Y == -4 && r.Coord.L == 0 {
			if zone != "" {
				t.Fatalf("corpus landmark (tag 2 at 0,-4,0) is not unique")
			}
			zone = r.Coord.Zone
		}
	}
	if zone == "" {
		t.Fatalf("corpus landmark (tag 2 at 0,-4,0) missing")
	}
	return zone
}

// corpusRoomAt returns the room of the zone with the given tag at (x,y,0).
func corpusRoomAt(t *testing.T, idx *Index, zone string, tag, x, y int) *IndexRoom {
	t.Helper()
	for _, r := range idx.Rooms() {
		if r.Coord.Zone == zone && r.Tag != nil && *r.Tag == tag && r.Coord.X == x && r.Coord.Y == y && r.Coord.L == 0 {
			return r
		}
	}
	t.Fatalf("corpus missing tag %d at (%d,%d,0) in the landmark zone", tag, x, y)
	return nil
}

// sameNamed matches every room of the goal's zone named like the goal (the
// to_hint-style target the router is given).
func sameNamed(goal *IndexRoom) func(*IndexRoom) bool {
	return func(r *IndexRoom) bool { return r.Zone == goal.Zone && r.Hint == goal.Hint }
}

// Corpus cells of the landmark zone: tag, x, y (all at l=0).
var (
	corpusHub      = [3]int{2, 0, -4}  // harbour gate, a hub
	corpusStreet   = [3]int{33, 0, -6} // main street
	corpusBank     = [3]int{99, -5, -8}
	corpusHallEnd  = [3]int{32, 2, -5} // south end of a hall, exit N only
	corpusInnFront = [3]int{30, 1, -6}
	corpusInn      = [3]int{31, 1, -5}
)

func corpusCell(t *testing.T, idx *Index, zone string, cell [3]int) *IndexRoom {
	t.Helper()
	return corpusRoomAt(t, idx, zone, cell[0], cell[1], cell[2])
}

// TestCorpusRouteBankEntryDirection is the golden case: a route into the town
// bank (ch=S-only) must ENTER from the south, i.e. the last emitted command is
// с (N) from the bank's south neighbor — NOT в (E), which the old visual-delta
// derivation wrongly emitted via a blank-Exits cell.
func TestCorpusRouteBankEntryDirection(t *testing.T) {
	idx := loadCorpus(t)
	town := corpusTown(t, idx)
	start := corpusCell(t, idx, town, corpusStreet)
	bank := corpusCell(t, idx, town, corpusBank)
	res := idx.FindPath(start.Coord, sameNamed(bank))
	if !res.Reachable {
		t.Fatalf("bank unreachable from the main street: %+v", res)
	}
	last := res.Steps[len(res.Steps)-1]
	if last.Command != "n" {
		t.Errorf("bank entry command = %q, want %q (с/N — the bank's only real exit is S, so enter from its south neighbor going N)",
			last.Command, "n")
	}
	assertRouteInvariant(t, idx, start.Coord, res)
	assertRouteReachesGoal(t, idx, start.Coord, res, bank.Coord)
}

// TestCorpusRouteBankMultiHopReachesInside is the multi-hop dead-end golden: a
// far-start to_hint-style route to the bank (single-exit S) must NOT stop on
// the bank's neighbor. It must end "…в; с" (the axis-changing final turn) and
// terminate AT the bank cell (-5,-8,0). This covers the dropped-final-turn bug
// that the 1-hop entry golden above cannot catch.
func TestCorpusRouteBankMultiHopReachesInside(t *testing.T) {
	idx := loadCorpus(t)
	town := corpusTown(t, idx)
	start := corpusCell(t, idx, town, corpusHub) // a far start
	bank := corpusCell(t, idx, town, corpusBank)
	res := idx.FindPath(start.Coord, sameNamed(bank))
	if !res.Reachable {
		t.Fatalf("bank unreachable from the harbour gate: %+v", res)
	}
	// Must terminate INSIDE the bank, not on its neighbor.
	assertRouteReachesGoal(t, idx, start.Coord, res, bank.Coord)
	assertRouteInvariant(t, idx, start.Coord, res)
	if last := res.Steps[len(res.Steps)-1]; last.Command != "n" {
		t.Errorf("final hop into bank = %q, want %q (с)", last.Command, "n")
	}
}

// TestCorpusRouteYuzhnayaMultiHopReachesInside is the second dead-end golden:
// route to the south end of a hall (single-exit N) from a far start must end
// inside it at (2,-5,0) and include the final turn, not stop on the neighbor.
func TestCorpusRouteYuzhnayaMultiHopReachesInside(t *testing.T) {
	idx := loadCorpus(t)
	town := corpusTown(t, idx)
	start := corpusCell(t, idx, town, corpusHub)
	hall := corpusCell(t, idx, town, corpusHallEnd)
	res := idx.FindPath(start.Coord, sameNamed(hall))
	if !res.Reachable {
		t.Fatalf("hall end unreachable: %+v", res)
	}
	assertRouteReachesGoal(t, idx, start.Coord, res, hall.Coord)
	assertRouteInvariant(t, idx, start.Coord, res)
	if last := res.Steps[len(res.Steps)-1]; last.Command != "s" {
		t.Errorf("final hop into the hall end = %q, want %q (ю — its only exit is N, enter from north going S)", last.Command, "s")
	}
}

// TestCorpusRouteGostinitsaEntryDirection asserts the inn entry (real entrance
// is в/E, per live ground truth) is emitted correctly when approached from the
// cell in front of the inn (its west neighbor).
func TestCorpusRouteGostinitsaEntryDirection(t *testing.T) {
	idx := loadCorpus(t)
	town := corpusTown(t, idx)
	start := corpusCell(t, idx, town, corpusInnFront)
	inn := corpusCell(t, idx, town, corpusInn)
	res := idx.FindPath(start.Coord, sameNamed(inn))
	if !res.Reachable {
		t.Fatalf("inn unreachable: %+v", res)
	}
	last := res.Steps[len(res.Steps)-1]
	if last.Command != "e" {
		t.Errorf("inn entry command = %q, want %q (в/E)", last.Command, "e")
	}
	assertRouteInvariant(t, idx, start.Coord, res)
	assertRouteReachesGoal(t, idx, start.Coord, res, inn.Coord)
}

// assertRouteInvariant is the strong, server-independent correctness check:
// EVERY emitted step's direction must be a real exit of the room it departs from
// (present in that room's authoritative ch, or edirs when ch is empty). A step
// whose direction isn't a real exit of its source room is the wrong-direction
// bug. Seam steps (RU command words, not single letters) are exempt — they carry
// the MUD's own seam command. Pipe-collapsed steps are checked at their entry
// direction (the run's departing direction).
func assertRouteInvariant(t *testing.T, idx *Index, start Coord, res PathResult) {
	t.Helper()
	cur := start
	for i, st := range res.Steps {
		if st.Seam {
			// A seam hops zones by the stored command; the next cur is its target.
			cur = seamNextCoord(idx, cur, st)
			continue
		}
		dir := cmdToDir(st.Command)
		if dir == "" {
			t.Fatalf("step %d command %q is not a canonical grid direction", i+1, st.Command)
		}
		room := idx.Room(cur)
		if room == nil {
			t.Fatalf("step %d departs from an unknown cell %+v", i+1, cur)
		}
		// The emitted direction must be a REAL edge from the departing cell to its
		// neighbor, by authoritative bidirectional connectivity (ConnectsTo): the
		// departing room advertises the exit, OR the neighbor advertises the reverse
		// back-link. A direction confirmed by neither endpoint is the
		// wrong-direction bug (a fabricated visual-adjacency edge).
		d := dirDelta[dir]
		nb := idx.Room(Coord{Zone: cur.Zone, X: cur.X + d.DX, Y: cur.Y + d.DY, L: cur.L + d.DL})
		if nb == nil {
			t.Errorf("INVARIANT VIOLATION step %d: emit %q (%s) from %q lands on no cell",
				i+1, st.Command, dir, room.Hint)
		} else if !room.ConnectsTo(dir, nb) {
			t.Errorf("INVARIANT VIOLATION step %d: emit %q (%s) from %q -> %q is not a real edge (A ch=%d edirs=%v; B ch=%d edirs=%v)",
				i+1, st.Command, dir, room.Hint, nb.Hint, room.Ch, room.EDirs, nb.Ch, nb.EDirs)
		}
		// advance cur by the run's total cells in this direction
		n := st.Cells
		if n < 1 {
			n = 1
		}
		cur = Coord{Zone: cur.Zone, X: cur.X + d.DX*n, Y: cur.Y + d.DY*n, L: cur.L + d.DL*n}
	}
}

// assertRouteReachesGoal asserts the route's final landed cell equals the target
// coord (not a neighbor). A truncated route is still all-valid-exits, so this is
// a SEPARATE assertion from the direction invariant — it catches the dropped
// final-turn-into-a-dead-end bug.
func assertRouteReachesGoal(t *testing.T, idx *Index, start Coord, res PathResult, goal Coord) {
	t.Helper()
	cur := start
	for _, st := range res.Steps {
		if st.Seam {
			cur = seamNextCoord(idx, cur, st)
			continue
		}
		d := dirDelta[cmdToDir(st.Command)]
		n := st.Cells
		if n < 1 {
			n = 1
		}
		cur = Coord{Zone: cur.Zone, X: cur.X + d.DX*n, Y: cur.Y + d.DY*n, L: cur.L + d.DL*n}
	}
	if cur != goal {
		t.Errorf("route did not REACH goal: ended at %+v, want %+v (dropped final hop?)", cur, goal)
	}
}

// seamNextCoord resolves the coord a seam step lands on (best effort by matching
// the step's target zone + hint).
func seamNextCoord(idx *Index, from Coord, st PathStep) Coord {
	for _, r := range idx.Rooms() {
		if r.Zone == st.ToZone && r.Hint == st.Hint {
			return r.Coord
		}
	}
	return from
}

// cmdToDir maps an emitted english move command (lowercase n/s/e/w/u/d) back to
// its canonical UPPER direction letter. Routes now emit english for grid AND
// seams (a seam's raw "на восток" derails the client), so the invariant sampler
// inverts the english command.
func cmdToDir(cmd string) string {
	for _, d := range dirOrder {
		if strings.ToLower(d) == cmd {
			return d
		}
	}
	return ""
}

// TestCorpusRouteInvariantSample runs the invariant over a sample of routes
// across the whole corpus (many zones): for each, every emitted grid step must
// be a real exit of its departing room. This catches the entire wrong-direction
// bug class server-independently.
func TestCorpusRouteInvariantSample(t *testing.T) {
	idx := loadCorpus(t)
	rooms := idx.Rooms()
	if len(rooms) == 0 {
		t.Skip("empty corpus")
	}
	// Deterministic sample: stride through the corpus, routing between pairs.
	checked := 0
	stride := len(rooms) / 200
	if stride < 1 {
		stride = 1
	}
	for i := 0; i < len(rooms); i += stride {
		start := rooms[i]
		if start.IsDT {
			continue
		}
		// target a room a bit further in the same zone (a concrete, reachable-ish
		// goal) — pick the next room in the same zone by index.
		var target *IndexRoom
		for j := i + 1; j < len(rooms); j++ {
			if rooms[j].Zone == start.Zone && !rooms[j].IsDT {
				target = rooms[j]
				break
			}
		}
		if target == nil {
			continue
		}
		goalCoord := target.Coord
		res := idx.FindPath(start.Coord, func(r *IndexRoom) bool {
			return r.Coord == goalCoord
		})
		if !res.Reachable {
			continue // disconnected pair — not a correctness failure
		}
		assertRouteInvariant(t, idx, start.Coord, res)
		// The route must actually REACH the goal cell, not stop at a neighbor.
		assertRouteReachesGoal(t, idx, start.Coord, res, goalCoord)
		checked++
	}
	if checked == 0 {
		t.Skip("no reachable route pairs sampled")
	}
	t.Logf("route invariant held over %d sampled corpus routes", checked)
}

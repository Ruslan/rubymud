package mapper

import (
	"testing"

	"rubymud/go/internal/storage"
)

// chMask builds a ch bitmask from direction letters (test helper).
func chMask(dirs ...string) int {
	m := 0
	for _, d := range dirs {
		if b, ok := chBitOrder[d]; ok {
			m |= 1 << b
		}
	}
	return m
}

// TestFindPathReachesAsymmetricDeadEnd is the regression guard for the dropped-
// final-turn bug: a single-exit dead-end target C whose neighbor B's map data
// OMITS the forward link (asymmetric ch) must still be reachable — C
// authoritatively advertises the back-link, so the edge B->C is real. Under the
// previous strict "departing room must advertise the exit" rule this route
// dropped the final hop and C was unreachable.
func TestFindPathReachesAsymmetricDeadEnd(t *testing.T) {
	// A(0,0) --в--> B(0,1) --в--> C(0,2). Axis: E => y+1.
	// C is single-exit W (points back at B). B's ch OMITS E (the forward link).
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "A", "a", "E", chMask("E")),
		mkRoom("Z", 0, 1, 0, 2, "B", "b", "W", chMask("W")), // B: no E advertised
		mkRoom("Z", 0, 2, 0, 3, "C", "c", "W", chMask("W")), // C: single-exit W back at B
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "C"
	})
	if !res.Reachable {
		t.Fatalf("asymmetric dead-end C should be reachable (C advertises the back-link): %+v", res)
	}
	// Must land INSIDE C at (0,2), with the final hop в.
	last := res.Steps[len(res.Steps)-1]
	if last.Command != "e" || last.Hint != "C" {
		t.Errorf("final hop into C = %q -> %q, want в -> C", last.Command, last.Hint)
	}
	if last.To != (Coord{"Z", 0, 2, 0}) {
		t.Errorf("final hop To = %+v, want C coordinate", last.To)
	}
	if len(res.Steps) != 2 {
		t.Errorf("route should be 2 hops (в; в), got %d: %+v", len(res.Steps), res.Steps)
	}
}

// TestFindPathStillRejectsDisplacedFalseEdge guards the previous fix: a
// permissive (no ch, no edirs) cell must NOT fabricate an edge into an explicit
// neighbor that denies the back-link (the displaced-room / wrong-direction bug).
func TestFindPathStillRejectsDisplacedFalseEdge(t *testing.T) {
	// P(0,0) is a blank permissive cell east-adjacent to bank-like B(0,1) whose
	// only exit is S (ch=S, so it does NOT connect W back to P). Stepping в from P
	// into B must be REJECTED (no reverse link); B is only reachable from its S
	// side. Provide that legit S approach via A(1,1)->B going N.
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "", "", "", 0),                 // P: permissive blank
		mkRoom("Z", 0, 1, 0, 2, "Bank", "b", "S", chMask("S")), // B: single-exit S
		mkRoom("Z", 1, 1, 0, 3, "SouthNb", "s", "N", chMask("N")),
	}
	idx := buildTestIndex(1, rooms)
	// From P, the bank must NOT be reachable by a fabricated в edge; it is only
	// reachable via its south neighbor. Route from the south neighbor works:
	res := idx.FindPath(Coord{"Z", 1, 1, 0}, func(r *IndexRoom) bool { return r.Hint == "Bank" })
	if !res.Reachable || res.Steps[len(res.Steps)-1].Command != "n" {
		t.Fatalf("bank should be entered via с from its south neighbor: %+v", res)
	}
	// And the permissive P must not offer a в edge into the bank (reverse denied).
	nbs, _ := idx.worldNeighbors(Coord{"Z", 0, 0, 0}, false)
	for _, nb := range nbs {
		if nb.to == (Coord{"Z", 0, 1, 0}) {
			t.Errorf("permissive cell fabricated a false edge into the bank: %+v", nb)
		}
	}
}

func TestFindPathLinear(t *testing.T) {
	idx := linearIndex()
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "Третья"
	})
	if !res.Reachable {
		t.Fatalf("expected reachable: %+v", res)
	}
	if len(res.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(res.Steps))
	}
	// Going south twice: english "s".
	if res.Steps[0].Command != "s" || res.Steps[1].Command != "s" {
		t.Errorf("commands = %v, want [s s]", []string{res.Steps[0].Command, res.Steps[1].Command})
	}
}

func TestFindPathRefusesDTTarget(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Старт", "start", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ловушка", "trap", "N", 0, withDT()),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "Ловушка"
	})
	if !res.DTTarget {
		t.Errorf("expected DTTarget refusal, got %+v", res)
	}
}

func TestFindPathExcludesDTOnRoute(t *testing.T) {
	// Straight corridor where the middle cell is a DT: no route past it.
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "A", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "B", "b", "N S", 0, withDT()),
		mkRoom("Z", 2, 0, 0, 3, "C", "c", "N", 0),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "C"
	})
	if res.Reachable {
		t.Errorf("route should be blocked by DT middle cell: %+v", res)
	}
}

func TestFindPathCollapsesPipeRun(t *testing.T) {
	// A(0) -> P1(1,pipe) -> P2(2,pipe) -> B(3), all connected N/S along the S
	// axis. The MUD traverses the whole pipe run with a single command, so the
	// three same-direction cells must collapse to ONE emitted "s" landing on B.
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Вход", "entry", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "", "", "N S", 0, withPipe()),
		mkRoom("Z", 2, 0, 0, 3, "", "", "N S", 0, withPipe()),
		mkRoom("Z", 3, 0, 0, 4, "Выход", "exit", "N", 0),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "Выход"
	})
	if !res.Reachable {
		t.Fatalf("expected reachable: %+v", res)
	}
	// Before collapse this would be 3 commands (ю;ю;ю); after collapse it is one.
	if len(res.Steps) != 1 {
		t.Fatalf("pipe run should collapse to 1 command, got %d: %+v", len(res.Steps), res.Steps)
	}
	st := res.Steps[0]
	if st.Command != "s" {
		t.Errorf("collapsed command = %q, want ю", st.Command)
	}
	if st.Cells != 3 {
		t.Errorf("collapsed step should span 3 cells, got %d", st.Cells)
	}
	if st.Hint != "Выход" {
		t.Errorf("collapsed step should land on Выход, got %q", st.Hint)
	}
	if st.To != (Coord{"Z", 3, 0, 0}) {
		t.Errorf("collapsed step To = %+v, want final pipe landing", st.To)
	}
}

func TestFindPathMixedNormalAndPipe(t *testing.T) {
	// A(0) --ю--> B(1,normal) --ю--> P(2,pipe) --ю--> C(3,normal).
	// Expect 2 emitted commands: "s" (A->B) and "s" (B->P->C collapsed).
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "A", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "B", "b", "N S", 0),
		mkRoom("Z", 2, 0, 0, 3, "", "", "N S", 0, withPipe()),
		mkRoom("Z", 3, 0, 0, 4, "C", "c", "N", 0),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "C"
	})
	if !res.Reachable {
		t.Fatalf("expected reachable: %+v", res)
	}
	if len(res.Steps) != 2 {
		t.Fatalf("mixed route should emit 2 commands, got %d: %+v", len(res.Steps), res.Steps)
	}
	if res.Steps[0].Command != "s" || res.Steps[0].Cells != 1 || res.Steps[0].Hint != "B" {
		t.Errorf("step1 wrong: %+v", res.Steps[0])
	}
	if res.Steps[1].Command != "s" || res.Steps[1].Cells != 2 || res.Steps[1].Hint != "C" {
		t.Errorf("step2 (collapsed pipe) wrong: %+v", res.Steps[1])
	}
}

func TestFindPathPipeDirectionChangeDoesNotCollapse(t *testing.T) {
	// A pipe cell where the corridor turns: A(0,0) --ю--> P(1,0,pipe) --в--> C(1,1).
	// Different directions must NOT collapse (server steps differ): 2 commands.
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "A", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "", "", "N E", 0, withPipe()),
		mkRoom("Z", 1, 1, 0, 3, "C", "c", "W", 0),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "C"
	})
	if !res.Reachable || len(res.Steps) != 2 {
		t.Fatalf("turning pipe should not collapse, want 2 commands: %+v", res)
	}
	if res.Steps[0].Command != "s" || res.Steps[1].Command != "e" {
		t.Errorf("commands = %q,%q, want ю,в", res.Steps[0].Command, res.Steps[1].Command)
	}
}

func TestFindPathFlagsDoor(t *testing.T) {
	// A --ю--> B where the ю exit from A is a DOOR ("(S)"). The step must be
	// flagged Door (CONFIRMED — the source face carries it) so the agent opens it.
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "A", "a", "(S)", 0),
		mkRoom("Z", 1, 0, 0, 2, "B", "b", "N", 0),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "B"
	})
	if !res.Reachable || len(res.Steps) != 1 {
		t.Fatalf("expected 1-step route: %+v", res)
	}
	if !res.Steps[0].Door || res.Steps[0].DoorKind != DoorConfirmed {
		t.Errorf("door step should be CONFIRMED: %+v", res.Steps[0])
	}
	if res.Steps[0].Command != "s" {
		t.Errorf("command = %q, want ю", res.Steps[0].Command)
	}
}

// TestFindPathPresumedDoorFromTargetReverseFace is the live field case: hop N
// into a cell whose SOUTH face records the door, while the SOURCE has no door on
// N. The same physical door was recorded one-sided; the emitter must PRESUME it.
// Mirrors Брумвель (7,-4)->(6,-4) with (6,-4) doors=S walking N (N: x-1).
func TestFindPathPresumedDoorFromTargetReverseFace(t *testing.T) {
	rooms := []storage.Room{
		// (7,-4) source "A" — exits N (no door recorded on this face).
		mkRoom("Брумвель", 7, -4, 0, 1, "A", "a", "N", chMask("N")),
		// (6,-4) target "B" — records a door on its SOUTH face: exits "(S)".
		mkRoom("Брумвель", 6, -4, 0, 2, "B", "b", "(S)", chMask("S")),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Брумвель", 7, -4, 0}, func(r *IndexRoom) bool {
		return r.Hint == "B"
	})
	if !res.Reachable || len(res.Steps) != 1 {
		t.Fatalf("expected 1-step route: %+v", res)
	}
	st := res.Steps[0]
	if st.Command != "n" {
		t.Errorf("command = %q, want с (north)", st.Command)
	}
	if st.DoorKind != DoorPresumed {
		t.Errorf("hop with only the target's reverse face carrying the door must be PRESUMED, got %+v", st)
	}
	if !st.Door {
		t.Errorf("presumed door should still set Door=true (any-door flag): %+v", st)
	}
}

// TestFindPathNoDoorIsClean: a hop where neither face records a door has no door
// flag of any kind.
func TestFindPathNoDoorIsClean(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "A", "a", "S", chMask("S")),
		mkRoom("Z", 1, 0, 0, 2, "B", "b", "N", chMask("N")),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Hint == "B"
	})
	if !res.Reachable || len(res.Steps) != 1 {
		t.Fatalf("expected 1-step route: %+v", res)
	}
	if res.Steps[0].Door || res.Steps[0].DoorKind != DoorNone {
		t.Errorf("clean hop should carry no door flag: %+v", res.Steps[0])
	}
}

// TestFindPathEnglishDir guards the new PathStep.Dir field: every grid hop
// carries its canonical LOWERCASE ENGLISH letter (n/s/e/w/u/d) so the REST
// map-path endpoint can emit a "w;e;s;n"-style walk for the command input. Uses
// all four planar directions + up/down.
func TestFindPathEnglishDir(t *testing.T) {
	// Start at center (1,1,0). Neighbors: N=(0,1) S=(2,1) W=(1,0) E=(1,2),
	// plus U=(1,1,1) D=(1,1,-1). We route S then E then U from a chain.
	// Build a small L-shaped chain: A(1,1,0)-S->B(2,1,0)-E->C(2,2,0)-U->D(2,2,1).
	rooms := []storage.Room{
		mkRoom("Z", 1, 1, 0, 1, "A", "a", "S", chMask("S")),
		mkRoom("Z", 2, 1, 0, 2, "B", "b", "N E", chMask("N", "E")),
		mkRoom("Z", 2, 2, 0, 3, "C", "c", "W U", chMask("W", "U")),
		mkRoom("Z", 2, 2, 1, 4, "D", "d", "D", chMask("D")),
	}
	idx := buildTestIndex(1, rooms)
	res := idx.FindPath(Coord{"Z", 1, 1, 0}, func(r *IndexRoom) bool { return r.Hint == "D" })
	if !res.Reachable || len(res.Steps) != 3 {
		t.Fatalf("expected 3-step route to D: %+v", res)
	}
	got := []string{res.Steps[0].Dir, res.Steps[1].Dir, res.Steps[2].Dir}
	want := []string{"s", "e", "u"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("step %d Dir = %q, want %q (canonical lowercase english)", i, got[i], want[i])
		}
	}
}

// TestFindPathSeamEmitsEnglishLetter: a seam hop now emits the canonical english
// letter derived from its .mm2 RU command ("на восток" -> "e"), NOT the raw
// command (which the client mis-parses as "надеть" and derails on). The raw
// command is preserved as an annotation, and Dir carries the english letter.
func TestFindPathSeamEmitsEnglishLetter(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "Берег", "shore", "E", 4),
		mkRoom("B", 9, 9, 0, 50, "Море", "sea", "N", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "B|на восток|50")}))
	res := idx.FindPath(Coord{"A", 0, 0, 0}, func(r *IndexRoom) bool { return r.Zone == "B" })
	if !res.Reachable || len(res.Steps) != 1 {
		t.Fatalf("seam route wrong: %+v", res)
	}
	st := res.Steps[0]
	if st.Command != "e" {
		t.Errorf("seam emitted command = %q, want %q (english, not raw 'на восток')", st.Command, "e")
	}
	if st.Dir != "e" {
		t.Errorf("seam Dir = %q, want %q", st.Dir, "e")
	}
	if st.To != (Coord{"B", 9, 9, 0}) {
		t.Errorf("seam To = %+v, want parsed target coordinate", st.To)
	}
	if st.SeamCommand != "на восток" {
		t.Errorf("raw seam command should be preserved as annotation, got %q", st.SeamCommand)
	}
	if st.SeamUnparsed {
		t.Errorf("a 'на восток' seam should parse to a direction, not be flagged unparsed")
	}
}

func TestFindPathSeamCrossing(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "Берег", "shore", "E", 4),
		mkRoom("B", 9, 9, 0, 50, "Море", "sea", "N", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "B|на восток|50")}))
	res := idx.FindPath(Coord{"A", 0, 0, 0}, func(r *IndexRoom) bool {
		return r.Zone == "B"
	})
	if !res.Reachable || len(res.Steps) != 1 {
		t.Fatalf("seam route wrong: %+v", res)
	}
	if !res.Steps[0].Seam || res.Steps[0].Command != "e" || res.Steps[0].ToZone != "B" {
		t.Errorf("seam step wrong: %+v", res.Steps[0])
	}
}

// TestFindPathSeamUnparsedFallsBackFlagged: a seam command that has no direction
// word ("войти") can't be mapped to a letter — it falls back to the raw command
// but is FLAGGED (SeamUnparsed), so it is surfaced rather than silently emitting
// an unusable token.
func TestFindPathSeamUnparsedFallsBackFlagged(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "Врата", "gate", "E", 4),
		mkRoom("B", 9, 9, 0, 50, "Двор", "yard", "N", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "B|войти|50")}))
	res := idx.FindPath(Coord{"A", 0, 0, 0}, func(r *IndexRoom) bool { return r.Zone == "B" })
	if !res.Reachable || len(res.Steps) != 1 {
		t.Fatalf("seam route wrong: %+v", res)
	}
	st := res.Steps[0]
	if !st.SeamUnparsed {
		t.Errorf("a non-directional seam command should be flagged SeamUnparsed: %+v", st)
	}
	if st.Command != "войти" {
		t.Errorf("unparsable seam should fall back to the raw command, got %q", st.Command)
	}
	if st.Dir != "" {
		t.Errorf("unparsable seam Dir should be empty, got %q", st.Dir)
	}
}

func TestFindPathSeamReadsManualAttrsAndShadowsParsedTwin(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "gate", "", "", 0),
		mkRoom("B", 9, 9, 0, 50, "yard", "", "", 0),
	}
	edges := deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "B|войти|50")})
	var parsed storage.MapEdge
	for _, e := range edges {
		if e.Kind == storage.EdgeKindSeam {
			parsed = e
			break
		}
	}
	if parsed.Kind == "" {
		t.Fatal("precondition: derived seam missing")
	}
	manual := parsed
	manual.ID = 0
	manual.Source = storage.EdgeSourceManual
	manual.EdgeAttrs = storage.EdgeAttrs{Weight: .25, Phrase: "open portal", Door: true, Locked: true, OpenCmd: "say friend", NoRoute: true}
	idx := BuildIndexWithEdges(1, rooms, append(edges, manual))
	from := Coord{"A", 0, 0, 0}
	if res := idx.FindPath(from, func(r *IndexRoom) bool { return r.Zone == "B" }); res.Reachable {
		t.Fatalf("manual no_route seam must shadow a parsed twin: %+v", res)
	}

	manual.NoRoute = false
	idx = BuildIndexWithEdges(1, rooms, []storage.MapEdge{parsed, manual})
	res := idx.FindPath(from, func(r *IndexRoom) bool { return r.Zone == "B" })
	if !res.Reachable || len(res.Steps) != 1 {
		t.Fatalf("manual seam attrs should remain routable: %+v", res)
	}
	st := res.Steps[0]
	if res.TotalWeight != .25 || st.Command != "open portal" || st.SeamUnparsed || !st.Door || !st.Locked || st.OpenAction != "say friend" {
		t.Errorf("manual seam attrs not reflected in route: %+v", st)
	}
}

func TestBuildIndexKeepsAutomapsOrderWithManualSeam(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "gate", "", "", 0),
		mkRoom("B", 9, 9, 0, 50, "yard", "", "", 0),
	}
	edges := deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "B|first|50", "B|second|50")})
	if len(edges) != 2 {
		t.Fatalf("derived seams = %d, want 2", len(edges))
	}
	edges[1].Source = storage.EdgeSourceManual
	idx := BuildIndexWithEdges(1, rooms, []storage.MapEdge{edges[1], edges[0]})
	from := idx.Room(Coord{Zone: "A", X: 0, Y: 0, L: 0})
	if from == nil || len(from.seams) != 2 || from.seams[0].Command != "first" || from.seams[1].Command != "second" {
		t.Fatalf("runtime seam order = %+v", from)
	}
}

// A portal into the grid cell next door beats the derived grid edge beside it
// on a tie (the target's own exits line derives that edge); weight still
// decides, a vetoed portal leaves the grid edge, and a hand-drawn grid face is
// never pushed behind the portal. Room names are invented.
func TestFindPathPortalIntoNeighbourCellBeatsDerivedGridEdgeOnTie(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Fern", 0, 0, 0, 1, "threshold", "moss", "N", chMask("N")),
		mkRoom("Fern", 0, 1, 0, 2, "burrow", "earth", "W", chMask("W")),
	}
	derived := storage.DeriveEdges(1, rooms)
	portal := func(attrs storage.EdgeAttrs) storage.MapEdge {
		e := storage.MapEdge{MapSetID: 1, Kind: storage.EdgeKindSeam, Source: storage.EdgeSourceManual, Passable: true,
			FromZone: "Fern", Command: "crawl burrow", TargetZone: "Fern", EdgeAttrs: attrs}
		e.SetTo(&storage.EdgeCell{Zone: "Fern", X: 0, Y: 1})
		return e
	}
	route := func(edges []storage.MapEdge) PathResult {
		t.Helper()
		res := BuildIndexWithEdges(1, rooms, edges).FindPath(Coord{"Fern", 0, 0, 0}, func(r *IndexRoom) bool { return r.Hint == "burrow" })
		if !res.Reachable || len(res.Steps) != 1 {
			t.Fatalf("route = %+v", res)
		}
		return res
	}
	if got := route(append(append([]storage.MapEdge{}, derived...), portal(storage.EdgeAttrs{Weight: 1}))).Steps[0]; got.Command != "crawl burrow" || !got.Seam {
		t.Errorf("tie: hop = %+v, want the portal", got)
	}
	if got := route(append(append([]storage.MapEdge{}, derived...), portal(storage.EdgeAttrs{Weight: 3}))).Steps[0]; got.Command != "e" {
		t.Errorf("heavier portal: hop = %+v, want the lighter grid edge", got)
	}
	if got := route(append(append([]storage.MapEdge{}, derived...), portal(storage.EdgeAttrs{Weight: 1, NoRoute: true}))).Steps[0]; got.Command != "e" {
		t.Errorf("vetoed portal: hop = %+v, want the grid edge", got)
	}
	manual := append([]storage.MapEdge{}, derived...)
	for i := range manual {
		if manual[i].Kind == storage.EdgeKindGrid && manual[i].FromY == 0 && manual[i].Dir == "E" {
			manual[i].Source = storage.EdgeSourceManual
		}
	}
	if got := route(append(manual, portal(storage.EdgeAttrs{Weight: 1}))).Steps[0]; got.Command != "e" {
		t.Errorf("hand-drawn grid face: hop = %+v, want it to keep its place", got)
	}
}

// A grid face the source room's own exits line lists keeps winning a tie over
// a portal into the same cell: "e" is the server's own word there.
func TestFindPathOwnExitBeatsPortalIntoSameCellOnTie(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Fern", 0, 0, 0, 1, "threshold", "moss", "N E", chMask("N", "E")),
		mkRoom("Fern", 0, 1, 0, 2, "burrow", "earth", "W", chMask("W")),
	}
	e := storage.MapEdge{MapSetID: 1, Kind: storage.EdgeKindSeam, Source: storage.EdgeSourceManual, Passable: true,
		FromZone: "Fern", Command: "pull lever", TargetZone: "Fern", EdgeAttrs: storage.EdgeAttrs{Weight: 1}}
	e.SetTo(&storage.EdgeCell{Zone: "Fern", X: 0, Y: 1})
	res := BuildIndexWithEdges(1, rooms, append(storage.DeriveEdges(1, rooms), e)).
		FindPath(Coord{"Fern", 0, 0, 0}, func(r *IndexRoom) bool { return r.Hint == "burrow" })
	if !res.Reachable || len(res.Steps) != 1 || res.Steps[0].Command != "e" || res.Steps[0].Seam {
		t.Fatalf("route = %+v, want the listed exit \"e\"", res)
	}
}

// A portal's command is sent as it is unless the whole command is a
// direction expression: "climb up" into the cell above (whose own "down"
// derives a grid edge up) and a far-away "crawl north" go verbatim, while an
// imported-style "на восток" (kept by a re-targeted legacy seam) and a bare
// "east" still become the step command. Room names are invented.
func TestFindPathPortalCommandEndingInDirectionIsSentVerbatim(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Fern", 0, 0, 0, 1, "loft", "planks", "N", chMask("N")),
		mkRoom("Fern", 0, 0, 1, 2, "attic", "dust", "D", chMask("D")),
		mkRoom("Fern", 5, 5, 0, 3, "far den", "earth", "S", chMask("S")),
		mkRoom("Fern", 9, 9, 0, 4, "far shore", "sand", "S", chMask("S")),
		mkRoom("Fern", 7, 7, 0, 5, "far ridge", "rock", "S", chMask("S")),
	}
	portal := func(command string, to storage.EdgeCell, order int) storage.MapEdge {
		e := storage.MapEdge{MapSetID: 1, Kind: storage.EdgeKindSeam, Source: storage.EdgeSourceManual, Passable: true,
			FromZone: "Fern", Command: command, TargetZone: "Fern", SeamOrder: order, EdgeAttrs: storage.EdgeAttrs{Weight: 1}}
		e.SetTo(&to)
		return e
	}
	edges := append(storage.DeriveEdges(1, rooms),
		portal("climb up", storage.EdgeCell{Zone: "Fern", L: 1}, 0),
		portal("crawl north", storage.EdgeCell{Zone: "Fern", X: 5, Y: 5}, 1),
		portal("на восток", storage.EdgeCell{Zone: "Fern", X: 9, Y: 9}, 2),
		portal("EAST", storage.EdgeCell{Zone: "Fern", X: 7, Y: 7}, 3),
	)
	idx := BuildIndexWithEdges(1, rooms, edges)
	for hint, want := range map[string]string{"attic": "climb up", "far den": "crawl north", "far shore": "e", "far ridge": "e"} {
		res := idx.FindPath(Coord{"Fern", 0, 0, 0}, func(r *IndexRoom) bool { return r.Hint == hint })
		if !res.Reachable || len(res.Steps) != 1 || res.Steps[0].Command != want || !res.Steps[0].Seam {
			t.Errorf("route to %s = %+v, want the single portal hop %q", hint, res, want)
		}
	}
	if d := SeamDir("climb up"); d != "" {
		t.Errorf("SeamDir(climb up) = %q, want none", d)
	}
}

// Two rooms without exit data are joined by the bare-adjacency fallback
// (source "grid"); a portal of the first into the second wins the tie, since
// no exits line of the source names that direction.
func TestFindPathPortalBeatsBareAdjacencyOnTie(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Fern", 0, 0, 0, 1, "threshold", "moss", "", 0),
		mkRoom("Fern", 0, 1, 0, 2, "burrow", "earth", "", 0),
	}
	derived := storage.DeriveEdges(1, rooms)
	grid := false
	for _, e := range derived {
		if e.Kind == storage.EdgeKindGrid && e.Source == storage.EdgeSourceGrid && e.FromY == 0 && e.Dir == "E" {
			grid = true
		}
	}
	if !grid {
		t.Fatalf("precondition: no bare-adjacency edge east: %+v", derived)
	}
	e := storage.MapEdge{MapSetID: 1, Kind: storage.EdgeKindSeam, Source: storage.EdgeSourceManual, Passable: true,
		FromZone: "Fern", Command: "crawl burrow", TargetZone: "Fern", EdgeAttrs: storage.EdgeAttrs{Weight: 1}}
	e.SetTo(&storage.EdgeCell{Zone: "Fern", X: 0, Y: 1})
	res := BuildIndexWithEdges(1, rooms, append(derived, e)).
		FindPath(Coord{"Fern", 0, 0, 0}, func(r *IndexRoom) bool { return r.Hint == "burrow" })
	if !res.Reachable || len(res.Steps) != 1 || res.Steps[0].Command != "crawl burrow" || !res.Steps[0].Seam {
		t.Fatalf("route = %+v, want the portal", res)
	}
}

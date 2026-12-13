package mapper

import (
	"testing"
	"time"

	"rubymud/go/internal/storage"
)

// The death-trap move guard asks the tracker where one more step leads
// (StepTargets) and the index whether a cell is an effective death trap
// (DeathTrapAt). These tests pin both halves on invented rooms.

func TestDeathTrapAtCountsAnEmptyMarkedCoordinateAndForgetsItOnUnmark(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Сырой погреб", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ржавая решётка", "b", "N", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	empty := Coord{"Z", 2, 0, 0}
	room := Coord{"Z", 1, 0, 0}
	if idx.DeathTrapAt(empty) || idx.DeathTrapAt(room) {
		t.Fatal("nothing is marked yet")
	}
	// Built from the stored annotation set (a rebuild keeps the empty mark).
	idx.ApplyAnnotationDT([]Coord{empty})
	if !idx.DeathTrapAt(empty) {
		t.Fatal("an empty coordinate marked dt must count as a death trap")
	}
	// A live annotate on a room flags the room; on an empty cell, the set.
	idx.SetAnnotationDT(room, true)
	if !idx.DeathTrapAt(room) || !idx.Room(room).IsDT {
		t.Fatal("an annotated room must be a death trap")
	}
	idx.SetAnnotationDT(empty, false)
	idx.SetAnnotationDT(room, false)
	if idx.DeathTrapAt(empty) || idx.DeathTrapAt(room) {
		t.Fatal("unmarking must clear both the empty coordinate and the room")
	}
}

func TestStepTargetsPredictsFromTheEndOfTheQueue(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Сырой погреб", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ржавая решётка", "b", "N S", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	tr := NewTracker(idx)
	if _, ok := tr.StepTargets("S"); ok {
		t.Fatal("no position yet (🔴): the tracker must not claim to know where a step leads")
	}
	tr.Anchor(Coord{"Z", 0, 0, 0})
	got, ok := tr.StepTargets("S")
	if !ok || len(got) != 1 || got[0] != (Coord{"Z", 1, 0, 0}) {
		t.Fatalf("first step = %v,%v, want the recorded neighbour", got, ok)
	}
	tr.PushMove("S")
	got, ok = tr.StepTargets("S")
	// The queued S may have landed (the step enters the unknown cell beyond) or
	// may yet be refused (the step enters the grate again): both are judged.
	if !ok || len(got) != 2 || got[0] != (Coord{"Z", 1, 0, 0}) || got[1] != (Coord{"Z", 2, 0, 0}) {
		t.Fatalf("step after a queued S = %v,%v, want the grate and the unknown cell beyond it", got, ok)
	}
	// 🔴 "lost at a coordinate" keeps Valid and the last coordinate (the
	// tracker's own lost-position shape): still no prediction.
	tr.pos = Position{Valid: true, Coord: Coord{"Z", 0, 0, 0}, Confidence: Red, Reason: "lost"}
	tr.pending = nil
	if _, ok := tr.StepTargets("S"); ok {
		t.Fatal("a 🔴 position must not predict a step, even with a last coordinate")
	}
	tr.Invalidate("lost")
	if _, ok := tr.StepTargets("S"); ok {
		t.Fatal("a 🔴 position must not predict a step")
	}
}

// A portal (seam) step leads to its target, not to the grid neighbour: the
// guard must refuse a step whose portal ends in a death trap even though the
// coordinate next door is harmless.
func TestStepTargetsFollowsAPortalIntoADeathTrap(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "Берег у переправы", "shore", "E", 4),
		mkRoom("B", 9, 9, 0, 50, "Омут", "pool", "N", 0, withDT()),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "B|на восток|50")}))
	tr := NewTracker(idx)
	tr.Anchor(Coord{"A", 0, 0, 0})
	got, ok := tr.StepTargets("E")
	if !ok || len(got) != 1 || got[0] != (Coord{"B", 9, 9, 0}) {
		t.Fatalf("portal step = %v,%v, want the portal target", got, ok)
	}
	if !idx.DeathTrapAt(got[0]) {
		t.Fatal("the portal target is a death trap")
	}
}

// A route never enters a cell that has no room, so a marked empty coordinate
// is never a hop; asked as a target it is unreachable. (The map walk and
// map-path refuse it as a death trap before planning; see session/web tests.)
func TestFindPathNeverRoutesIntoAMarkedEmptyCoordinate(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Сырой погреб", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ржавая решётка", "b", "N S", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	empty := Coord{"Z", 2, 0, 0}
	idx.ApplyAnnotationDT([]Coord{empty})
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool { return r.Coord == empty })
	if res.Reachable {
		t.Fatalf("a route into a marked empty coordinate: %+v", res)
	}
	res = idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool { return r.Coord == (Coord{"Z", 1, 0, 0}) })
	if !res.Reachable {
		t.Fatalf("the room next to the mark must stay reachable: %+v", res)
	}
}

// A target behind a death trap: «Сухой колодец» (3,0) is reached from the start
// (0,0) only through the trap at (2,0) — a recorded room with a mark, or the
// empty marked cell nobody could record. The router refuses and says why; once a
// detour is on the map it takes the detour and never the trap.
func TestFindPathSaysWhenTheOnlyRouteGoesThroughADeathTrap(t *testing.T) {
	start, trap, target := Coord{"Z", 0, 0, 0}, Coord{"Z", 2, 0, 0}, Coord{"Z", 3, 0, 0}
	toTarget := func(r *IndexRoom) bool { return r.Coord == target }
	line := func(withTrapRoom bool, startExits, targetExits string) []storage.Room {
		rooms := []storage.Room{
			mkRoom("Z", 0, 0, 0, 1, "Глиняный спуск", "a", startExits, 0),
			mkRoom("Z", 1, 0, 0, 2, "Осыпь", "b", "N S", 0),
			mkRoom("Z", 3, 0, 0, 4, "Сухой колодец", "d", targetExits, 0),
		}
		if withTrapRoom {
			rooms = append(rooms, mkRoom("Z", 2, 0, 0, 3, "Провал", "c", "N S", 0))
		}
		return rooms
	}
	for _, tc := range []struct {
		name     string
		trapRoom bool
	}{{"recorded trap room", true}, {"empty marked cell", false}} {
		t.Run(tc.name, func(t *testing.T) {
			rooms := line(tc.trapRoom, "S", "N")
			idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
			if tc.trapRoom {
				if res := idx.FindPath(start, toTarget); !res.Reachable {
					t.Fatalf("precondition: unmarked, the straight way is a route: %+v", res)
				}
			}
			idx.ApplyAnnotationDT([]Coord{trap})
			res := idx.FindPath(start, toTarget)
			if res.Reachable || !res.TrapOnly || res.Reason != "the only known route to the target goes through a death trap" {
				t.Fatalf("want a trap-only refusal, got %+v", res)
			}

			// The detour, east and around: the route takes it, never the trap.
			rooms = append(line(tc.trapRoom, "S E", "N E"),
				mkRoom("Z", 0, 1, 0, 5, "Ивняк", "e", "W S", 0),
				mkRoom("Z", 1, 1, 0, 6, "Брод", "f", "N S", 0),
				mkRoom("Z", 2, 1, 0, 7, "Галечник", "g", "N S", 0),
				mkRoom("Z", 3, 1, 0, 8, "Плёс", "h", "N W", 0),
			)
			idx = BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
			idx.ApplyAnnotationDT([]Coord{trap})
			res = idx.FindPath(start, toTarget)
			if !res.Reachable || res.TrapOnly || len(res.Steps) != 5 {
				t.Fatalf("want the 5-step detour, got %+v", res)
			}
			for _, st := range res.Steps {
				if st.To == trap {
					t.Fatalf("the detour route enters the trap: %+v", res.Steps)
				}
			}
		})
	}
}

func TestFindPathKeepsPlainNoRouteWhenATrapIsNotTheCause(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Глиняный спуск", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Осыпь", "b", "N S", 0),
		mkRoom("Z", 2, 0, 0, 3, "Провал", "c", "N", 0), // a dead end
		mkRoom("Z", 5, 5, 0, 4, "Сухой колодец", "d", "N", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	idx.ApplyAnnotationDT([]Coord{{"Z", 2, 0, 0}})
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool { return r.Coord == (Coord{"Z", 5, 5, 0}) })
	if res.Reachable || res.TrapOnly || res.Reason != "no route to target in the active set" {
		t.Fatalf("a trap the route could not use anyway must not be blamed: %+v", res)
	}
}

// A queued step that the MUD refuses with a line the format does not list stays
// in the queue. The next step must still be judged from where the player really
// is: the grate (1,0) with the marked cell west of it (1,-1), a queued N that
// never happened, then W.
func TestStepTargetsJudgesFromEveryCellTheQueueCouldHaveLeft(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Сырой погреб", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ржавая решётка", "b", "N S", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	trap := Coord{"Z", 1, -1, 0}
	idx.ApplyAnnotationDT([]Coord{trap})
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 1, 0, 0})
	tr.PushMove("N")
	got, ok := tr.StepTargets("W")
	if !ok || !containsCoord(got, trap) || !containsCoord(got, Coord{"Z", 0, -1, 0}) {
		t.Fatalf("W after a queued N = %v,%v, want both the cell west of the cellar and the trap west of the grate", got, ok)
	}
}

// A face marked "no passage" whose far cell is a death trap: the step is still
// judged (the plain neighbour), and a queued step through such a face keeps its
// starting cell instead of switching the guard off.
func TestStepTargetsSeesTheTrapBeyondANegatedFace(t *testing.T) {
	cell := mkRoom("Z", 0, 0, 0, 1, "Застава", "шлагбаум", "E", chMask("E"))
	trap := mkRoom("Z", 1, 0, 0, 2, "Яма", "яма", "N", 0, withDT())
	wall := storage.MapEdge{MapSetID: 1, Kind: storage.EdgeKindGrid, Source: storage.EdgeSourceManual,
		Passable: false, FromZone: "Z", FromX: 0, FromY: 0, FromL: 0, Dir: "S"}
	to := storage.EdgeCell{Zone: "Z", X: 1, Y: 0, L: 0}
	wall.SetTo(&to)
	idx := BuildIndexWithEdges(1, []storage.Room{cell, trap}, []storage.MapEdge{wall})
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	got, ok := tr.StepTargets("S")
	if !ok || !containsCoord(got, Coord{"Z", 1, 0, 0}) {
		t.Fatalf("S through the negated face = %v,%v, want the trap beyond it", got, ok)
	}
	west := Coord{"Z", 0, -1, 0}
	idx.ApplyAnnotationDT([]Coord{west})
	tr.PushMove("S") // bumps the wall; the refusal is not seen yet
	got, ok = tr.StepTargets("W")
	if !ok || !containsCoord(got, west) {
		t.Fatalf("W after a queued S into the wall = %v,%v, want the marked cell west", got, ok)
	}
}

// A pipe run that leaves the map ends in the room-less cell beyond its last pipe
// cell; when that cell is marked, the guard must see it.
func TestStepTargetsFollowsAPipeRunOffTheMapIntoAMarkedCell(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Начало", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 0, "", "", "N S", 0, withPipe()),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	trap := Coord{"Z", 2, 0, 0}
	idx.ApplyAnnotationDT([]Coord{trap})
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	got, ok := tr.StepTargets("S")
	if !ok || !containsCoord(got, trap) {
		t.Fatalf("S down the pipe = %v,%v, want the marked cell where the run leaves the map", got, ok)
	}
}

// A command that is not a direction word but is a recorded passage: a portal's
// command, or a grid face's traversal phrase.
func TestCommandTargetsFindsPortalsAndPhrases(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "Берег у переправы", "shore", "E", 4),
		mkRoom("B", 9, 9, 0, 50, "Омут", "pool", "N", 0, withDT()),
	}
	draft := seamDraft(rooms[0], "B|прыгнуть в омут|50")
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{draft}))
	tr := NewTracker(idx)
	tr.Anchor(Coord{"A", 0, 0, 0})
	got, ok := tr.CommandTargets("Прыгнуть в омут")
	if !ok || len(got) != 1 || got[0] != (Coord{"B", 9, 9, 0}) {
		t.Fatalf("portal command = %v,%v, want the portal target", got, ok)
	}
	if got, ok := tr.CommandTargets("смотреть"); !ok || len(got) != 0 {
		t.Fatalf("a command that takes no passage = %v,%v", got, ok)
	}
}

func containsCoord(cells []Coord, c Coord) bool {
	for _, x := range cells {
		if x == c {
			return true
		}
	}
	return false
}

// Every combination of the queued steps: each is answered on its own, so a
// refused S does not cancel the E after it. From the field (0,0) with S then E
// queued the player may be at (0,0), (1,0), (0,1) or (1,1); a step N is judged
// from all four — (-1,1) is where it leads if S failed and E succeeded.
func TestStepTargetsJudgesFromEveryCombinationOfTheQueue(t *testing.T) {
	rooms := []storage.Room{mkRoom("Z", 0, 0, 0, 1, "Поле", "a", "N S E W", 0)}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	tr.PushMove("E")
	j, ok := tr.StepTargetsByLikelihood("N")
	if !ok || len(j.Likely) != 1 || j.Likely[0] != (Coord{"Z", 0, 1, 0}) || j.Truncated {
		t.Fatalf("N after S,E = %+v,%v, want (0,1) as the likely cell", j, ok)
	}
	if len(j.Hypothetical) != 3 {
		t.Fatalf("N after S,E hypothetical = %v, want one cell per other combination", j.Hypothetical)
	}
	for _, want := range []Coord{{"Z", -1, 0, 0}, {"Z", 0, 0, 0}, {"Z", -1, 1, 0}} {
		if !containsCoord(j.Hypothetical, want) {
			t.Fatalf("N after S,E hypothetical = %v, missing %v", j.Hypothetical, want)
		}
	}
}

// A long queue: the cell the whole queue leads to is the likely one, and the
// trap beyond it is seen.
func TestStepTargetsJudgesTheEndOfALongQueue(t *testing.T) {
	rooms := []storage.Room{mkRoom("Z", 0, 0, 0, 1, "Поле", "a", "N S E W", 0)}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	for i := 0; i < 16; i++ {
		tr.PushMove("N")
	}
	for i := 0; i < 16; i++ {
		tr.PushMove("E")
	}
	trap := Coord{"Z", -16, 17, 0}
	idx.ApplyAnnotationDT([]Coord{trap})
	j, ok := tr.StepTargetsByLikelihood("E")
	if !ok || len(j.Likely) != 1 || j.Likely[0] != trap || j.Truncated {
		t.Fatalf("E after 16N 16E: %+v ok=%v, want the trap as the likely cell", j.Likely, ok)
	}
}

// Past maxQueuePositions the list is cut short and says so: the guard holds.
func TestStepTargetsSaysWhenTheCombinationsAreTooMany(t *testing.T) {
	rooms := []storage.Room{mkRoom("Z", 0, 0, 0, 1, "Поле", "a", "N S E W U D", 0)}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	for i := 0; i < 36; i++ {
		tr.PushMove([]string{"N", "E", "U"}[i%3])
	}
	j, ok := tr.StepTargetsByLikelihood("E")
	if !ok || !j.Truncated {
		t.Fatalf("36 queued N/E/U steps: truncated=%v ok=%v, want the cap reported", j.Truncated, ok)
	}
	if len(j.Likely) != 1 || j.Likely[0] != (Coord{"Z", -12, 13, 12}) {
		t.Fatalf("the likely cell is still the end of the queue: %v", j.Likely)
	}
}

func TestPassageCommandsListsPortalsPhrasesAndCorridors(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "Берег у переправы", "shore", "E", 4),
		mkRoom("B", 9, 9, 0, 50, "Омут", "pool", "N", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "B|Прыгнуть в омут|50")}))
	set := idx.PassageCommands()
	if _, ok := set["прыгнуть в омут"]; !ok {
		t.Fatalf("passage commands = %v, want the portal command", set)
	}
	if _, ok := set["смотреть"]; ok {
		t.Fatal("a command that is no passage is not in the set")
	}
}

// The guard's split: from the end of the queue (likely) and from the other
// combinations (hypothetical).
func TestStepTargetsByLikelihoodSplitsTheEndOfTheQueueFromTheRest(t *testing.T) {
	rooms := []storage.Room{mkRoom("Z", 0, 0, 0, 1, "Поле", "a", "N S E W", 0)}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	j, ok := tr.StepTargetsByLikelihood("E")
	if !ok || len(j.Likely) != 1 || j.Likely[0] != (Coord{"Z", 0, 1, 0}) || len(j.Hypothetical) != 0 {
		t.Fatalf("empty queue: %+v, want only the confirmed position's step as likely", j)
	}
	tr.PushMove("S")
	j, ok = tr.StepTargetsByLikelihood("E")
	if !ok || len(j.Likely) != 1 || j.Likely[0] != (Coord{"Z", 1, 1, 0}) ||
		len(j.Hypothetical) != 1 || j.Hypothetical[0] != (Coord{"Z", 0, 1, 0}) {
		t.Fatalf("after S: %+v", j)
	}
}

// Steps the MUD refused in words the format does not know stay queued; a look
// sent after them well after the newest one, answered with the cell we hold,
// clears them (the phantom step: a "u" typed at a menu, a look much later).
func TestALookAnsweredInPlaceClearsStaleQueuedSteps(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Сырой погреб", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ржавая решётка", "b", "N S E", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	tr := NewTracker(idx)
	clock := withFakeClock(tr)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	cellar := RoomEvent{Hint: "Сырой погреб", Desc: "a", Exits: "S"}
	tr.Reconcile(cellar)
	tr.PushMove("S")
	tr.PushMove("E")
	clock.advance(10 * time.Second)
	tr.NoteLook()
	pos, _ := tr.Reconcile(cellar)
	if tr.PendingCount() != 0 || pos.Coord != (Coord{"Z", 0, 0, 0}) || pos.Confidence != Green || tr.LookClears() != 1 {
		t.Fatalf("after the look: pending=%v pos=%+v clears=%d, want the queue cleared at the cellar", tr.Pending(), pos, tr.LookClears())
	}
}

// The first queued move's OWN block, right after the move, into a neighbour
// that prints the very text of the cell we hold, is that move's — whatever
// look was sent after it. Each case ends as it would without the look rule.
func TestALookNeverClaimsAFreshMovesOwnBlock(t *testing.T) {
	cell := RoomEvent{Hint: "Келья", Desc: "d", Exits: "N S"}
	t.Run("unmapped neighbour", func(t *testing.T) {
		rooms := []storage.Room{mkRoom("Z", 1, 0, 0, 1, "Келья", "d", "N S", 0), mkRoom("Z", 2, 0, 0, 2, "Двор", "y", "N", 0)}
		tr := NewTracker(BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil)))
		tr.Anchor(Coord{"Z", 1, 0, 0})
		tr.Reconcile(cell)
		tr.PushMove("N")
		tr.NoteLook()
		pos, _ := tr.Reconcile(cell)
		if pos.Coord != (Coord{"Z", 0, 0, 0}) || pos.Confidence != Yellow || tr.PendingCount() != 0 || tr.LookClears() != 0 {
			t.Fatalf("pos=%+v pending=%v, want the step taken into the unmapped cell", pos, tr.Pending())
		}
	})
	t.Run("door that hides an exit", func(t *testing.T) {
		b := mkRoom("Z", 1, 0, 0, 2, "Келья", "d", "N S E", 0)
		b.MutableExits = `["E"]`
		rooms := []storage.Room{mkRoom("Z", 2, 0, 0, 1, "Келья", "d", "N S", 0), b, mkRoom("Z", 0, 0, 0, 3, "Зал", "z", "S", 0)}
		tr := NewTracker(BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil)))
		tr.Anchor(Coord{"Z", 2, 0, 0})
		tr.PushMove("N")
		tr.PushMove("N")
		tr.NoteLook()
		pos, _ := tr.Reconcile(cell)
		if pos.Coord != (Coord{"Z", 1, 0, 0}) || len(tr.Pending()) != 1 || tr.LookClears() != 0 {
			t.Fatalf("pos=%+v pending=%v, want the first step into the door cell and the second still queued", pos, tr.Pending())
		}
	})
	t.Run("stale exits", func(t *testing.T) {
		rooms := []storage.Room{mkRoom("Z", 1, 0, 0, 1, "Келья", "d", "N S", 0), mkRoom("Z", 0, 0, 0, 2, "Келья", "d", "S E", 0)}
		tr := NewTracker(BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil)))
		tr.Anchor(Coord{"Z", 1, 0, 0})
		tr.Reconcile(cell)
		tr.PushMove("N")
		tr.NoteLook()
		pos, _ := tr.Reconcile(cell)
		if pos.Coord != (Coord{"Z", 0, 0, 0}) || pos.Confidence != Yellow || tr.PendingCount() != 0 || tr.LookClears() != 0 {
			t.Fatalf("pos=%+v pending=%v, want the step taken into the neighbour with stale exits", pos, tr.Pending())
		}
	})
}

func TestHasDeathTrapsFollowsTheMarks(t *testing.T) {
	trap := mkRoom("Z", 1, 0, 0, 2, "Яма", "p", "N", 0, withDT())
	rooms := []storage.Room{mkRoom("Z", 0, 0, 0, 1, "Поле", "a", "S", 0)}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	if idx.HasDeathTraps() {
		t.Fatal("no traps yet")
	}
	idx.SetAnnotationDT(Coord{"Z", 5, 5, 0}, true)
	if !idx.HasDeathTraps() {
		t.Fatal("a dt mark is a trap")
	}
	idx.SetAnnotationDT(Coord{"Z", 5, 5, 0}, false)
	if idx.HasDeathTraps() {
		t.Fatal("the mark was removed")
	}
	withRoom := append(rooms, trap)
	if !BuildIndexWithEdges(1, withRoom, deriveFixtureEdges(1, withRoom, nil)).HasDeathTraps() {
		t.Fatal("a native is_dt room is a trap")
	}
}

package session

import (
	"encoding/json"
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

// seamTwinWalkHarness is an invented coast whose seam lands on a room that has
// the same name and exits as the grid cell the seam leaves from's southern
// neighbour. In brief mode (name and exits only) the two are indistinguishable
// by text: only the hop the walk took tells them apart.
//
//	zone Кромь:  (0,0) Кромка Шурши [N S]  --seam north-->  zone Хруп: (5,5) Над ямой Хрупы [N E S]
//	             (1,0) Над ямой Хрупы [N E S]                           (6,5) Плёс Хрупы [N]
//
// portal turns the seam into a hand-drawn portal: an exact target and the
// player's own command.
func seamTwinWalkHarness(t *testing.T, seam string, portal bool) (*Session, *recordingConn) {
	t.Helper()
	room := func(zone string, x, y, tag int, hint, desc string, dirs ...string) storage.Room {
		edirs, _ := json.Marshal(dirs)
		return storage.Room{Zone: zone, X: x, Y: y, Tag: intPtr(tag), Hint: hint, Desc: desc,
			Exits: strings.Join(dirs, " "), EDirs: string(edirs), Doors: "[]"}
	}
	rooms := []storage.Room{
		room("Кромь", 0, 0, 1, "Кромка Шурши", "Мокрый песок у самой воды.", "N", "S"),
		room("Кромь", 1, 0, 2, "Над ямой Хрупы", "Мелкая вода над песчаной ямой.", "N", "E", "S"),
		room("Хруп", 5, 5, 3, "Над ямой Хрупы", "Тёмная вода над глубокой ямой.", "N", "E", "S"),
		room("Хруп", 6, 5, 4, "Плёс Хрупы", "Тихая заводь среди камней.", "N"),
	}
	edges := storage.DeriveImportedEdges(1, rooms, []storage.LegacySeamDraft{{From: storage.EdgeCell{Zone: "Кромь"}, Entries: []string{seam}}})
	if portal {
		for i := range edges {
			if edges[i].Kind == storage.EdgeKindSeam {
				edges[i].Source = storage.EdgeSourceManual
				edges[i].TargetTag = nil
			}
		}
	}
	store := newTestStore(t)
	conn := &recordingConn{}
	s := &Session{sessionID: 1, store: store, conn: conn, vm: vm.New(store, 1), clients: map[int]clientSink{},
		mapTracker: mapper.NewTracker(mapper.BuildIndexWithEdges(1, rooms, edges))}
	s.mapTracker.Anchor(mapper.Coord{Zone: "Кромь", X: 0, Y: 0, L: 0})
	return s, conn
}

// feedBriefRoom feeds an RMUD brief-mode answer (prompt, name, exits) through
// the session's incoming-line path, exactly as the game's lines arrive.
func feedBriefRoom(s *Session, name, exits string) {
	for _, line := range []string{"", "912ж 377б -4400123о 7310м Выходы:С>", name, "[ Exits: " + exits + " ]"} {
		s.observeIncomingLine(line, line)
	}
}

// A walk across a seam in brief mode: the seam's landing has the same name and
// exits as a grid neighbour of the cell the seam leaves. A typed step is
// confirmed exactly (its direction is queued and predicted through the seam);
// the walk's hop must be confirmed just as exactly, not stall as an ambiguous
// match until the route times out.
func TestMapWalkBriefSeamLandingTwinOfGridNeighbourIsConfirmed(t *testing.T) {
	for _, tc := range []struct {
		name, seam, first string
		portal            bool
	}{
		{"direction seam", "Хруп|на север|3", "n\n", false},
		{"unparsed seam", "Хруп|лезть на скалу|3", "лезть на скалу\n", false},
		{"portal with its own command", "Хруп|карабкаться вверх|3", "карабкаться вверх\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, conn := seamTwinWalkHarness(t, tc.seam, tc.portal)
			st := s.StartMapWalk(mapper.Coord{Zone: "Хруп", X: 6, Y: 5, L: 0})
			if !st.Active || conn.String() != tc.first {
				t.Fatalf("start = %+v writes=%q, want the seam hop %q", st, conn.String(), tc.first)
			}

			feedBriefRoom(s, "Над ямой Хрупы", "N E S")

			s.mapMu.Lock()
			pos := s.mapTracker.Position()
			s.mapMu.Unlock()
			landing := mapper.Coord{Zone: "Хруп", X: 5, Y: 5, L: 0}
			if !pos.Valid || pos.Confidence != mapper.Green || pos.Coord != landing {
				t.Fatalf("seam landing position = %+v, want green at %v", pos, landing)
			}
			if got := conn.String(); got != tc.first+"s\n" {
				t.Fatalf("writes after the seam landing = %q, want the next hop", got)
			}
			feedBriefRoom(s, "Плёс Хрупы", "N")
			if st, active := s.MapWalkSnapshot(); active {
				t.Fatalf("walk did not complete: %+v", st)
			}
		})
	}
}

// lineWalkHarness is an invented straight line (0,0) -> (1,0) -> (2,0),
// walked south, with proper exits on every cell.
func lineWalkHarness(t *testing.T) (*Session, *recordingConn) {
	t.Helper()
	room := func(x, tag int, hint string, dirs ...string) storage.Room {
		edirs, _ := json.Marshal(dirs)
		return storage.Room{Zone: "Z", X: x, Tag: intPtr(tag), Hint: hint, Desc: hint + " без описания.",
			Exits: strings.Join(dirs, " "), EDirs: string(edirs), Doors: "[]"}
	}
	rooms := []storage.Room{
		room(0, 1, "Шуршащий двор", "S"),
		room(1, 2, "Хрупкий мост", "N", "S"),
		room(2, 3, "Пыльный тупик", "N"),
	}
	store := newTestStore(t)
	conn := &recordingConn{}
	s := &Session{sessionID: 1, store: store, conn: conn, vm: vm.New(store, 1), clients: map[int]clientSink{},
		mapTracker: mapper.NewTracker(mapper.BuildIndexWithEdges(1, rooms, storage.DeriveEdges(1, rooms)))}
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z"})
	return s, conn
}

// A walk step into the cell it was sent to, whose room now shows an exit the
// map lacks (a passage grew): the name agrees, nothing the map records is
// missing. The position stays yellow with the diff, as for a typed step, but
// the walk goes on; the next step's block checks the cell again.
func TestMapWalkStepIntoARoomThatGrewAnExitGoesOn(t *testing.T) {
	s, conn := lineWalkHarness(t)
	s.StartMapWalk(mapper.Coord{Zone: "Z", X: 2})
	feedBriefRoom(s, "Хрупкий мост", "N S U")

	s.mapMu.Lock()
	pos := s.mapTracker.Position()
	s.mapMu.Unlock()
	if pos.Confidence != mapper.Yellow || pos.Coord != (mapper.Coord{Zone: "Z", X: 1}) || len(pos.ExitsAddedLive) != 1 {
		t.Fatalf("step into the grown room = %+v, want yellow with +U", pos)
	}
	if got := conn.String(); got != "s\ns\n" {
		t.Fatalf("writes = %q, want the walk to go on", got)
	}
	feedBriefRoom(s, "Пыльный тупик", "N")
	if st, active := s.MapWalkSnapshot(); active {
		t.Fatalf("walk did not complete: %+v", st)
	}
	s.mapMu.Lock()
	pos = s.mapTracker.Position()
	s.mapMu.Unlock()
	if pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z", X: 2}) {
		t.Fatalf("final position = %+v, want green at the target", pos)
	}
}

// Every other divergence still holds the walk: an exit the map records is
// missing (the route may need it), or the name is all that agrees while an
// exit is both gained and lost.
func TestMapWalkStepWithAMissingExitStillWaits(t *testing.T) {
	for _, exits := range []string{"N", "N U"} {
		s, conn := lineWalkHarness(t)
		s.StartMapWalk(mapper.Coord{Zone: "Z", X: 2})
		feedBriefRoom(s, "Хрупкий мост", exits)
		if got := conn.String(); got != "s\n" {
			t.Fatalf("exits %q: writes = %q, want the walk to wait", exits, got)
		}
		if st, active := s.MapWalkSnapshot(); !active || st.State != "running" {
			t.Fatalf("exits %q: walk = %+v active=%v, want it still waiting", exits, st, active)
		}
	}
}

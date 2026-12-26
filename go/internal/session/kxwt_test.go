package session

import (
	"fmt"
	"strings"
	"time"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newKxwtLineSession is a session on the real schema with the given room
// format, a client sink and a command queue nobody drains.
func newKxwtLineSession(t *testing.T, profile mapper.Profile, key string) (*Session, *storage.Store, *msgSink) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.New().String()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.MigrateForTest(db); err != nil {
		t.Fatal(err)
	}
	store := storage.NewTestStore(db)
	rec, err := store.CreateSession("kxwt", "localhost", 4000)
	if err != nil {
		t.Fatal(err)
	}
	sess := &Session{sessionID: rec.ID, conn: &recordingConn{}, store: store, vm: vm.New(store, rec.ID),
		clients: map[int]clientSink{}, cmdQueue: make(chan cmdItem, 8),
		mapDetector: mapper.NewSpecDetector(profile, mapper.DetectorInfo{Key: key})}
	sess.mapMu.Lock()
	sess.syncFormatRulesLocked()
	sess.mapMu.Unlock()
	sink := &msgSink{}
	sess.AttachClient("kxwt-test", sink.add)
	t.Cleanup(sess.closeLua)
	return sess, store, sink
}

// A step on Alter Aeon with kxwt on, synthetic text in the real shape: the
// frame comes after the prompt and before the room. Its lines are stored but
// not shown, never reach the room text, and identify the room; the server's
// short name is the room's name (the text name line of a shop also carries an
// address).
var kxwtStepLines = []string{
	"\x1b[1m<120hp 80m 150mv>\x1b[0m",
	"",
	"kxwt_audio move/step",
	"kxwt_sky 0 1 0",
	"kxwt_rvnum 71002 1 1 -3100 41 0 0",
	"kxwt_terrain 2",
	"kxwt_rshort A cramped, smoky forge",
	"kxwt_area 7100 You are near the ferry landing.",
	"kxwt_walkdir 0",
	"\x1b[1mA cramped, smoky forge \x1b[0m- \x1b[1m\x1b[35mhttp://example.test/shops/7",
	"\x1b[37m\x1b[0mSoot blackens the low beams of this forge.",
	"",
	"\x1b[0m\x1b[35mAn anvil squats on a stump here.",
	"\x1b[37m\x1b[0m[Exits: east south ]",
	"kxwt_prompt 70 70 60 60 150 150",
	"",
	"\x1b[1m<120hp 80m 150mv>\x1b[0m",
}

func TestKxwtLinesAreStoredHiddenAndIdentifyTheRoom(t *testing.T) {
	sess, store, sink := newKxwtLineSession(t, mapper.BuiltinAlterAeon(), "alter-aeon")
	for _, line := range kxwtStepLines {
		sess.processLine(line)
	}
	if shown := sink.texts(); strings.Contains(shown, "kxwt") || !strings.Contains(shown, "Soot blackens") {
		t.Fatalf("game window shows:\n%s", shown)
	}
	room, ok := sess.LastRoomEvent()
	if !ok || room.Hint != "A cramped, smoky forge" || room.Desc != "Soot blackens the low beams of this forge." || room.Exits != "east south" {
		t.Fatalf("room = %+v", room)
	}
	if room.Kxwt == nil || room.Kxwt.Vnum != 71002 || room.Kxwt.Area != 7100 || !room.Kxwt.HasWalkdir || room.Kxwt.X != -3100 || room.Kxwt.Y != 41 {
		t.Fatalf("frame = %+v", room.Kxwt)
	}
	logs, err := store.RecentMudLogs(sess.sessionID, 100)
	if err != nil {
		t.Fatal(err)
	}
	stored := 0
	for _, e := range logs {
		if strings.HasPrefix(e.PlainText, "kxwt") {
			stored++
			gag := false
			for _, o := range e.Overlays {
				gag = gag || (o.OverlayType == "gag" && o.SourceType == "kxwt")
			}
			if !gag {
				t.Errorf("stored kxwt line %q has no gag overlay", e.PlainText)
			}
		}
	}
	if stored != 8 {
		t.Fatalf("stored kxwt lines = %d, want 8", stored)
	}

	// Shown on request, from the next line on.
	sess.SetShowKxwt(true)
	sess.processLine("kxwt_time 610 morning 10:10 am")
	if !strings.Contains(sink.texts(), "kxwt_time 610") {
		t.Fatal("a shown kxwt line did not reach the game window")
	}
}

// The server announces support on every login: an auto-enabling format sends
// its enable command once per connection.
func TestKxwtAutoEnableOncePerConnection(t *testing.T) {
	sess, _, _ := newKxwtLineSession(t, mapper.BuiltinAlterAeon(), "alter-aeon")
	sess.processLine("kxwt_supported")
	sess.processLine("kxwt_supported")
	if len(sess.cmdQueue) != 1 {
		t.Fatalf("queued %d commands, want 1", len(sess.cmdQueue))
	}
	if item := <-sess.cmdQueue; item.line != "set kxwt on" || item.source != "connect" {
		t.Fatalf("queued %+v", item)
	}
}

// A format without kxwt (RMUD here) sees kxwt lines as ordinary text: shown,
// no command sent, no frame.
func TestKxwtLinesAreOrdinaryTextWithoutTheOptIn(t *testing.T) {
	sess, _, sink := newKxwtLineSession(t, mapper.BuiltinRMUD(), "rmud")
	sess.processLine("kxwt_supported")
	sess.processLine("kxwt_rvnum 5 1 1 0 0 0 0")
	if len(sess.cmdQueue) != 0 {
		t.Fatal("RMUD sent a kxwt command")
	}
	if !strings.Contains(sink.texts(), "kxwt_supported") || !strings.Contains(sink.texts(), "kxwt_rvnum 5") {
		t.Fatalf("game window:\n%s", sink.texts())
	}
	if sess.kxwtFrames.Pending() {
		t.Fatal("RMUD assembled a frame")
	}
}

// aaKxwtRoom is one room as Alter Aeon sends it with kxwt on: the frame
// before the text, the prompt values after the exits. Synthetic text.
func aaKxwtRoom(frame []string, name, desc, exits string) []string {
	out := []string{"", "kxwt_audio move/step", "kxwt_time 600 morning 10:00 am"}
	out = append(out, frame...)
	out = append(out,
		"\x1b[1m"+name+"\x1b[0m",
		"\x1b[37m\x1b[0m"+desc,
		"\x1b[37m\x1b[0m[Exits: "+exits+" ]",
		"kxwt_prompt 70 70 60 60 150 150",
		"",
		"\x1b[1m<70hp 60m 150mv>\x1b[0m",
	)
	return out
}

func newKxwtRecordingSession(t *testing.T) (*Session, *storage.Store, int64) {
	t.Helper()
	store := newProfileTestStore(t)
	setID, err := store.CreateEmptyMapSet("alter aeon")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := store.CreateSession("kxwt-obs", "localhost", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetActiveMapSetID(rec.ID, setID); err != nil {
		t.Fatal(err)
	}
	s := &Session{
		sessionID: rec.ID, store: store, conn: &recordingConn{},
		mapTracker:       mapper.NewTracker(mapper.BuildIndexWithEdges(setID, nil, nil)),
		mapDetector:      mapper.NewSpecDetector(mapper.BuiltinAlterAeon(), mapper.DetectorInfo{Key: "alter-aeon"}),
		mapRecordingMode: MapRecordingOff, clients: map[int]clientSink{}, done: make(chan struct{}),
		cmdQueue: make(chan cmdItem, 8),
	}
	s.mapMu.Lock()
	s.syncFormatRulesLocked()
	s.mapMu.Unlock()
	return s, store, setID
}

func (s *Session) kxwtTestLines(lines []string) {
	for _, raw := range lines {
		s.observeIncomingLine(stripANSI(raw), raw)
	}
}

// kxwtTestSend writes a command as the player typed it.
func (s *Session) kxwtTestSend(cmd string) {
	if _, err := s.writeCommandPayloadFrom([]byte(cmd+"\n"), true); err != nil {
		panic(err)
	}
	s.observeOutgoingMove(cmd, "input")
}

// kxwtTestSendTrigger writes a command a trigger sent.
func (s *Session) kxwtTestSendTrigger(cmd string) {
	if _, err := s.writeCommandPayload([]byte(cmd + "\n")); err != nil {
		panic(err)
	}
	s.observeOutgoingMove(cmd, "trigger")
}

func (s *Session) kxwtTestIdle() bool {
	s.kxwtJobMu.Lock()
	defer s.kxwtJobMu.Unlock()
	return !s.kxwtJobRunning && len(s.kxwtJobs) == 0
}

// OBS with kxwt on an empty map set: the start room opens a zone named after
// its area, steps are placed by the game's coordinates and recorded as
// corridors, a portal into a new area opens a new zone and records the
// command, a look and a recall record nothing, and a revisit is green by vnum
// even when a line of the description changed — no conflict anywhere.
func TestKxwtObsRecordsAreasCoordinatesPortalsAndRevisitsByVnum(t *testing.T) {
	s, store, setID := newKxwtRecordingSession(t)
	const landing = "You are near the ferry landing."
	jetty := []string{"kxwt_rvnum 71002 1 1 -3100 41 0 0", "kxwt_rshort A tarred jetty", "kxwt_area 7100 " + landing}
	s.kxwtTestLines(aaKxwtRoom(jetty, "A tarred jetty", "Planks creak over grey water.", "north east"))
	if pos := s.mapTracker.Position(); pos.Valid {
		t.Fatalf("an empty map placed the player: %+v", pos)
	}
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatalf("start on an empty set with kxwt: %v", err)
	}
	kxwtWait(t, s.kxwtTestIdle)
	zone := "You are near the ferry landing"
	want := func(cell mapper.Coord, vnum int64) {
		t.Helper()
		kxwtWait(t, s.kxwtTestIdle)
		s.mapMu.Lock()
		pos := s.mapTracker.Position()
		room := s.mapTracker.Index().RoomByVnum(vnum)
		mode := s.mapRecordingMode
		s.mapMu.Unlock()
		if room == nil || room.Coord != cell {
			t.Fatalf("vnum %d at %+v, want %+v", vnum, room, cell)
		}
		if !pos.Valid || pos.Confidence != mapper.Green || pos.Coord != cell {
			t.Fatalf("position %+v, want green at %+v", pos, cell)
		}
		if mode != MapRecordingRecording && mode != MapRecordingArmed {
			t.Fatalf("recording mode %q (reason %q)", mode, s.MapRecordingState().Reason)
		}
	}
	want(mapper.Coord{Zone: zone}, 71002)

	s.kxwtTestSend("north")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 71001 1 1 -3100 42 0 0", "kxwt_rshort A rope walk", "kxwt_area 7100 " + landing, "kxwt_walkdir 0"},
		"A rope walk", "Coils of rope lie in the sun.", "east south"))
	want(mapper.Coord{Zone: zone, X: -1}, 71001)

	s.kxwtTestSend("east")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 71003 1 1 -3099 42 0 0", "kxwt_rshort A net loft", "kxwt_area 7100 " + landing, "kxwt_walkdir 1"},
		"A net loft", "Nets hang drying from the rafters.", "west"))
	want(mapper.Coord{Zone: zone, X: -1, Y: 1}, 71003)

	s.kxwtTestSend("enter oak")
	oak := []string{"kxwt_rvnum 72010 1 1 900 -40 0 0", "kxwt_rshort Inside a hollow oak", "kxwt_area 7200 The Hollow Oak"}
	s.kxwtTestLines(aaKxwtRoom(oak, "Inside a hollow oak", "Light filters through knotholes.", "down"))
	want(mapper.Coord{Zone: "The Hollow Oak"}, 72010)

	s.kxwtTestSend("look")
	s.kxwtTestLines(aaKxwtRoom(oak, "Inside a hollow oak", "Light filters through knotholes.", "down"))
	want(mapper.Coord{Zone: "The Hollow Oak"}, 72010)

	s.kxwtTestSend("recall")
	s.kxwtTestLines(aaKxwtRoom(append(append([]string{}, jetty...), "kxwt_audio move/recall"), "A tarred jetty", "Planks creak over grey water.", "north east"))
	want(mapper.Coord{Zone: zone}, 71002)

	// The same room with a different line of description: still the room.
	s.kxwtTestSend("north")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 71001 1 1 -3100 42 0 0", "kxwt_rshort A rope walk", "kxwt_area 7100 " + landing, "kxwt_walkdir 0"},
		"A rope walk", "Coils of rope lie in the rain.", "east south"))
	want(mapper.Coord{Zone: zone, X: -1}, 71001)

	rooms, _ := store.ListRooms(setID)
	edges, _ := store.ListMapEdges(setID)
	if len(rooms) != 4 {
		t.Fatalf("rooms = %d, want 4", len(rooms))
	}
	var corridors, portals int
	for _, e := range edges {
		switch {
		case e.Kind == storage.EdgeKindCorridor:
			corridors++
		case e.Kind == storage.EdgeKindSeam:
			portals++
			if e.Command != "enter oak" || e.FromZone != zone || e.TargetZone != "The Hollow Oak" {
				t.Errorf("portal %+v", e)
			}
		}
	}
	if corridors != 4 || portals != 1 {
		t.Fatalf("corridors=%d portals=%d, want 4 and 1 (recall and look record nothing)", corridors, portals)
	}
	if st := s.MapRecordingState(); st.Conflict != nil {
		t.Fatalf("conflict: %+v", st.Conflict)
	}
}

func TestKxwtLocatesByVnumWithoutRecording(t *testing.T) {
	s, _, _ := newKxwtRecordingSession(t)
	v1, v2 := int64(301), int64(302)
	rooms := []storage.Room{
		{Zone: "Hall", X: 0, Y: 0, Hint: "A long hall", Desc: "Torches gutter.", Exits: "north", EDirs: `["N"]`, Doors: `[]`, Vnum: &v1},
		{Zone: "Hall", X: -1, Y: 0, Hint: "A long hall", Desc: "Torches gutter.", Exits: "south", EDirs: `["S"]`, Doors: `[]`, Vnum: &v2},
	}
	s.mapMu.Lock()
	s.mapTracker = mapper.NewTracker(mapper.BuildIndexWithEdges(s.mapTracker.Index().MapSetID, rooms, nil))
	s.mapMu.Unlock()
	// Text that matches nothing on the map, a vnum the map knows.
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 302 1 1 0 1 0 0", "kxwt_rshort A long hall", "kxwt_area 3 Halls"},
		"A long hall", "Torches gutter and smoke.", "south"))
	if pos := s.mapTracker.Position(); !pos.Valid || pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Hall", X: -1}) {
		t.Fatalf("known vnum, changed text: %+v", pos)
	}
	// An unknown vnum whose text is exactly a mapped room with another vnum.
	s.kxwtTestSend("look")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 399 1 1 5 5 0 0", "kxwt_rshort A long hall", "kxwt_area 3 Halls"},
		"A long hall", "Torches gutter.", "north"))
	if pos := s.mapTracker.Position(); pos.Confidence == mapper.Green {
		t.Fatalf("the text put an unknown vnum on another vnum's room: %+v", pos)
	}
}

// kxwtPrompt is the server's prompt line, which ends every response.
const kxwtPrompt = "\x1b[1m<70hp 60m 150mv>\x1b[0m"

func kxwtCorridors(t *testing.T, store *storage.Store, setID int64) map[string]string {
	t.Helper()
	edges, err := store.ListMapEdges(setID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range edges {
		if e.Kind == storage.EdgeKindCorridor && e.ToZone != nil {
			out[fmt.Sprintf("%d,%d %s", e.FromX, e.FromY, e.Dir)] = fmt.Sprintf("%d,%d", *e.ToX, *e.ToY)
		}
	}
	return out
}

func startKxwtObs(t *testing.T, s *Session) {
	t.Helper()
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 800 1 1 0 0 0 0", "kxwt_rshort A stair foot", "kxwt_area 8 Stairs"},
		"A stair foot", "Steps climb into the dark.", "west up"))
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	kxwtWait(t, s.kxwtTestIdle)
}

// A step the server refuses in words the format does not know ends its
// response (the prompt) with no frame: it is dropped, and a later step whose
// walkdir is not one of the verified values is read through its own command,
// not through the refused one.
func TestKxwtRefusedStepDoesNotLeakIntoALaterMove(t *testing.T) {
	s, store, setID := newKxwtRecordingSession(t)
	startKxwtObs(t, s)
	s.kxwtTestSend("west")
	s.kxwtTestLines([]string{"A locked grate bars the way.", "", kxwtPrompt})
	// A creature blocking the way: a refusal with no frame too.
	s.kxwtTestSend("west")
	s.kxwtTestLines([]string{"A surly ogre blocks your path, preventing you from passing.", "", kxwtPrompt})
	s.kxwtTestSend("up")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 801 1 1 0 0 1 0", "kxwt_rshort A stair head", "kxwt_area 8 Stairs", "kxwt_walkdir 4"},
		"A stair head", "Wind moans through a slit.", "down"))
	kxwtWait(t, s.kxwtTestIdle)
	got := kxwtCorridors(t, store, s.mapTracker.Index().MapSetID)
	if got["0,0 U"] != "0,0" || got["0,0 W"] != "" {
		t.Fatalf("corridors %v: want the climb recorded as up, nothing west", got)
	}
	_ = setID
}

// A frame without walkdir records a portal only for a command the player
// typed, read in that command's own response: not after "say" has been
// answered (a summon), not for a trigger's command; typed ahead, the portal
// keeps its command and the step after it its direction.
func TestKxwtPortalOnlyForATypedCommandInItsOwnResponse(t *testing.T) {
	s, store, _ := newKxwtRecordingSession(t)
	startKxwtObs(t, s)
	portals := func() []string {
		edges, _ := store.ListMapEdges(s.mapTracker.Index().MapSetID)
		var out []string
		for _, e := range edges {
			if e.Kind == storage.EdgeKindSeam {
				out = append(out, e.Command)
			}
		}
		return out
	}
	// "say hello" is answered; then the server moves the player (a summon).
	s.kxwtTestSend("say hello")
	s.kxwtTestLines([]string{"You say 'hello'", "", kxwtPrompt})
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 900 1 1 50 50 0 0", "kxwt_rshort A summoning circle", "kxwt_area 9 Circle"},
		"A summoning circle", "Chalk lines glow faintly.", "east"))
	kxwtWait(t, s.kxwtTestIdle)
	if p := portals(); len(p) != 0 {
		t.Fatalf("a summon recorded portals %v", p)
	}
	// A trigger's command answered by a move.
	s.kxwtTestSendTrigger("enter circle")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 901 1 1 51 50 0 0", "kxwt_rshort Beyond the circle", "kxwt_area 9 Circle"},
		"Beyond the circle", "Ash drifts on a still wind.", "west"))
	kxwtWait(t, s.kxwtTestIdle)
	if p := portals(); len(p) != 0 {
		t.Fatalf("a trigger's command recorded portals %v", p)
	}
	// Typed ahead: "enter arch" then "east" before either is answered.
	s.kxwtTestSend("enter arch")
	s.kxwtTestSend("east")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 902 1 1 70 70 0 0", "kxwt_rshort Under the arch", "kxwt_area 9 Circle"},
		"Under the arch", "Vines hang from old stone.", "east"))
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 903 1 1 71 70 0 0", "kxwt_rshort A vine tunnel", "kxwt_area 9 Circle", "kxwt_walkdir 1"},
		"A vine tunnel", "Leaves brush your face.", "west"))
	kxwtWait(t, s.kxwtTestIdle)
	if p := portals(); len(p) != 1 || p[0] != "enter arch" {
		t.Fatalf("typed-ahead portals %v, want [enter arch]", p)
	}
	idx := s.mapTracker.Index()
	arch, tunnel := idx.RoomByVnum(902), idx.RoomByVnum(903)
	if arch == nil || tunnel == nil || !arch.HasPassageTo("E", tunnel.Coord) {
		t.Fatal("the step after the portal lost its direction")
	}
}

// Once the server has sent frames this connection, a room block without
// one (a scry, a look into the next room) does not move the position.
func TestKxwtFramelessBlockDoesNotMoveThePosition(t *testing.T) {
	s, _, _ := newKxwtRecordingSession(t)
	startKxwtObs(t, s)
	before := s.mapTracker.Position()
	s.kxwtTestSend("look west")
	s.kxwtTestLines([]string{"\x1b[1mA stair foot\x1b[0m", "\x1b[37m\x1b[0mSteps climb into the dark.", "\x1b[37m\x1b[0m[Exits: west up ]", "", kxwtPrompt})
	s.kxwtTestSend("scry")
	s.kxwtTestLines([]string{"\x1b[1mA distant crypt\x1b[0m", "\x1b[37m\x1b[0mBones line the walls.", "\x1b[37m\x1b[0m[Exits: north ]", "", kxwtPrompt})
	if pos := s.mapTracker.Position(); pos.Coord != before.Coord || pos.Confidence != before.Confidence {
		t.Fatalf("a frameless block moved the position: %+v -> %+v", before, pos)
	}
	if room, _ := s.LastRoomEvent(); room.Hint != "A stair foot" || room.Kxwt == nil {
		t.Fatalf("live room became %+v", room)
	}
	kxwtWait(t, s.kxwtTestIdle)
	if n := len(s.mapTracker.Index().Rooms()); n != 1 {
		t.Fatalf("rooms = %d, want 1", n)
	}
}

// Open country: 8×8 tiles step by 8 on the server's grid and by one cell on
// the map, across the edge from a 1×1 area.
func TestKxwtObsPlacesLargeTilesOneCellPerStep(t *testing.T) {
	s, _, _ := newKxwtRecordingSession(t)
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 100 1 1 -3001 21 0 0", "kxwt_rshort A lane end", "kxwt_area 10 Village"},
		"A lane end", "The lane ends at a stile.", "east"))
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	kxwtWait(t, s.kxwtTestIdle)
	s.kxwtTestSend("east")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 200 8 8 -3000 16 0 0", "kxwt_rshort Stubble field", "kxwt_area 20 Open fields", "kxwt_walkdir 1"},
		"Stubble field", "Cut stalks crunch underfoot.", "east west"))
	s.kxwtTestSend("east")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 201 8 8 -2992 16 0 0", "kxwt_rshort Barley field", "kxwt_area 20 Open fields", "kxwt_walkdir 1"},
		"Barley field", "Barley sways.", "west north"))
	s.kxwtTestSend("north")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 202 8 8 -2992 24 0 0", "kxwt_rshort Hay meadow", "kxwt_area 20 Open fields", "kxwt_walkdir 0"},
		"Hay meadow", "Hay stands in ricks.", "south"))
	kxwtWait(t, s.kxwtTestIdle)
	idx := s.mapTracker.Index()
	for vnum, want := range map[int64]mapper.Coord{200: {Zone: "Open fields"}, 201: {Zone: "Open fields", Y: 1}, 202: {Zone: "Open fields", X: -1, Y: 1}} {
		if r := idx.RoomByVnum(vnum); r == nil || r.Coord != want {
			t.Fatalf("vnum %d at %+v, want %+v", vnum, r, want)
		}
	}
}

// kxwtWait waits for the kxwt record worker; generous for -race runs.
func kxwtWait(t *testing.T, cond func() bool) {
	t.Helper()
	waitForWithin(t, 10*time.Second, cond)
}

// A response without a prompt (a pager) leaves the log one command behind.
// A portal is still recorded for the command that caused the room: a typed
// command at the head of the commands sent within the last 5 s, with only
// steps after it — not for an older one whose answer had no prompt.
func TestKxwtPortalAfterAPromptlessResponse(t *testing.T) {
	s, store, _ := newKxwtRecordingSession(t)
	now := time.Now()
	s.kxwtNow = func() time.Time { return now }
	startKxwtObs(t, s)
	s.kxwtTestSend("help maps")
	s.kxwtTestLines([]string{"MAPS", "Maps are drawn by hand.", "[Press return to continue, q to quit]"})
	s.kxwtTestSend("q")
	s.kxwtTestLines([]string{"", kxwtPrompt})
	now = now.Add(20 * time.Second) // the player reads, then walks on
	s.kxwtTestSend("enter oak")
	s.kxwtTestLines(aaKxwtRoom([]string{"kxwt_rvnum 950 1 1 300 300 0 0", "kxwt_rshort Inside an oak", "kxwt_area 95 Oakwood"},
		"Inside an oak", "Sap smells sweet here.", "out"))
	kxwtWait(t, s.kxwtTestIdle)
	edges, _ := store.ListMapEdges(s.mapTracker.Index().MapSetID)
	var portals []string
	for _, e := range edges {
		if e.Kind == storage.EdgeKindSeam {
			portals = append(portals, e.Command)
		}
	}
	if len(portals) != 1 || portals[0] != "enter oak" {
		t.Fatalf("portals %v, want [enter oak]", portals)
	}
}

// kxwt turned off in the game: the player typing "set kxwt off" resumes text
// tracking at once; otherwise three room blocks in a row without a frame do.
func TestKxwtFramelessBlocksResumeTextTrackingWhenKxwtIsOff(t *testing.T) {
	block := func(name string) []string {
		return []string{"\x1b[1m" + name + "\x1b[0m", "\x1b[37m\x1b[0mA plain room.", "\x1b[37m\x1b[0m[Exits: north ]", "", kxwtPrompt}
	}
	live := func(s *Session) string { r, _ := s.LastRoomEvent(); return r.Hint }

	s, _, _ := newKxwtRecordingSession(t)
	startKxwtObs(t, s)
	s.kxwtTestSend("look")
	s.kxwtTestLines(block("First plain room"))
	s.kxwtTestSend("look")
	s.kxwtTestLines(block("Second plain room"))
	if got := live(s); got != "A stair foot" {
		t.Fatalf("live room %q after two frameless blocks, want the framed one", got)
	}
	s.kxwtTestSend("look")
	s.kxwtTestLines(block("Third plain room"))
	if got := live(s); got != "Third plain room" {
		t.Fatalf("live room %q after three frameless blocks, want text tracking back", got)
	}

	s, _, _ = newKxwtRecordingSession(t)
	startKxwtObs(t, s)
	s.kxwtTestSend("set kxwt off")
	s.kxwtTestLines([]string{"Client trigger mode disabled.", "", kxwtPrompt})
	s.kxwtTestSend("look")
	s.kxwtTestLines(block("A plain room"))
	if got := live(s); got != "A plain room" {
		t.Fatalf("live room %q after set kxwt off, want text tracking back", got)
	}
}

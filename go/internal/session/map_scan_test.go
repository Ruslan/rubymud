package session

import (
	"strings"
	"sync"
	"testing"
	"time"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

type scanFeedSpy struct{ feeds int }

func (d *scanFeedSpy) Feed(mapper.Line) (mapper.RoomEvent, bool) {
	d.feeds++
	return mapper.RoomEvent{Hint: "scan text became a room"}, true
}
func (*scanFeedSpy) Reset()                        {}
func (*scanFeedSpy) Describe() mapper.DetectorInfo { return mapper.DetectorInfo{Key: "scan-spy"} }

type scanMessageLog struct {
	mu    sync.Mutex
	items []ServerMsg
}

func (l *scanMessageLog) snapshot() []ServerMsg {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ServerMsg(nil), l.items...)
}

func scanHarness(t *testing.T) (*Session, *recordingConn, *scanMessageLog) {
	t.Helper()
	tag := 1
	room := storage.Room{Zone: "Z", X: 0, Y: 0, L: 0, Tag: &tag, Hint: "Start", Desc: "start", Exits: "E U D", EDirs: `["E","U","D"]`, Doors: `[]`}
	tr := mapper.NewTracker(buildTestMapIndex(7, []storage.Room{room}))
	tr.Anchor(mapper.Coord{Zone: "Z"})
	conn := &recordingConn{}
	messages := &scanMessageLog{}
	s := &Session{
		conn: conn, mapTracker: tr,
		mapDetector: mapper.NewSpecDetector(mapper.BuiltinRMUD(), mapper.DetectorInfo{Key: "rmud"}),
		lastRoom:    mapper.RoomEvent{Hint: "Start", Desc: "start", Exits: "E U D"}, lastRoomOK: true,
		mapRecordingMode: MapRecordingOff, mapWalkEpoch: 42, done: make(chan struct{}),
		clients: map[int]clientSink{1: {id: 1, name: "test", send: func(msg ServerMsg) error {
			messages.mu.Lock()
			defer messages.mu.Unlock()
			messages.items = append(messages.items, msg)
			return nil
		}}},
	}
	return s, conn, messages
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition did not become true")
}

func TestMapRecordingAutoScanCapturesBoundedSixDirectionOutput(t *testing.T) {
	s, conn, messages := scanHarness(t)
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })

	for _, line := range []string{
		"На востоке: Тропка в жмыхоре.",
		"Орк стоит здесь.",
		" Наверху: Таверна.",
		"Внизу: слишком темно.",
		"",
	} {
		s.observeIncomingLine(line, line)
	}
	waitFor(t, func() bool {
		for _, msg := range messages.snapshot() {
			if msg.Type == "room_scan" && len(msg.RoomScan) == 3 {
				return true
			}
		}
		return false
	})
	var got ServerMsg
	for _, msg := range messages.snapshot() {
		if msg.Type == "room_scan" {
			got = msg
		}
	}
	if got.Zone != "Z" || got.RoomX != 0 || got.RoomY != 0 || got.RoomL != 0 {
		t.Fatalf("scan coordinate = %+v", got)
	}
	if got.RoomScanRecordingRevision == 0 {
		t.Fatal("scan lacks recording revision fence")
	}
	joined := ""
	for _, hint := range got.RoomScan {
		joined += hint.Dir + "=" + hint.Hint + "\n"
	}
	for _, want := range []string{"E=Тропка в жмыхоре.", "U=Таверна.", "D=слишком темно."} {
		if !strings.Contains(joined, want) {
			t.Errorf("scan hints %q missing %q", joined, want)
		}
	}
	if strings.Contains(joined, "Орк") {
		t.Fatalf("interleaved noise captured: %q", joined)
	}
	snapshot, ok := s.RoomScanSnapshot()
	if !ok || len(snapshot.RoomScan) != 3 {
		t.Fatalf("scan not available for reconnect: %+v, %v", snapshot, ok)
	}
	snapshot.RoomScan[0].Hint = "consumer mutation"
	fresh, _ := s.RoomScanSnapshot()
	if fresh.RoomScan[0].Hint == "consumer mutation" {
		t.Fatal("scan snapshot aliases caller memory")
	}
}

func TestManualConfiguredScanCapturesNewDynamicDownExit(t *testing.T) {
	tag := 1
	room := storage.Room{Zone: "Жмыхорье", X: -2, Y: -7, L: 0, Tag: &tag, Hint: "Среди бочек", Desc: "Тесный угол заставлен бочками.", Exits: "", EDirs: `[]`, Doors: `[]`}
	tr := mapper.NewTracker(buildTestMapIndex(7, []storage.Room{room}))
	tr.Anchor(mapper.Coord{Zone: "Жмыхорье", X: -2, Y: -7})
	conn := &recordingConn{}
	messages := &scanMessageLog{}
	s := &Session{
		conn: conn, mapTracker: tr,
		mapDetector: mapper.NewSpecDetector(mapper.BuiltinRMUD(), mapper.DetectorInfo{Key: "rmud"}),
		lastRoom:    mapper.RoomEvent{Hint: "Среди бочек", Desc: "Тесный угол заставлен бочками.", Exits: "none"}, lastRoomOK: true,
		mapRecordingMode: MapRecordingArmed, mapRecordingEpoch: 1, mapWalkEpoch: 42, done: make(chan struct{}),
		clients: map[int]clientSink{1: {id: 1, name: "test", send: func(msg ServerMsg) error {
			messages.mu.Lock()
			defer messages.mu.Unlock()
			messages.items = append(messages.items, msg)
			return nil
		}}},
	}

	handled, err := s.writeManualMapScan("scan")
	if err != nil || !handled {
		t.Fatalf("manual configured scan handled=%v err=%v", handled, err)
	}
	if got := conn.String(); got != "scan\n" {
		t.Fatalf("wire = %q", got)
	}
	for _, line := range []string{"     Внизу: Сырой лаз под настилом уходит во тьму.", ""} {
		s.observeIncomingLine(line, line)
	}
	for _, msg := range messages.snapshot() {
		if msg.Type == "room_scan" && len(msg.RoomScan) == 1 && msg.RoomScan[0].Dir == "D" && msg.RoomScan[0].Hint == "Сырой лаз под настилом уходит во тьму." {
			return
		}
	}
	t.Fatalf("manual D scan was not published: %+v", messages.snapshot())
}

// After a brief step through an open mutable hatch, the probe scans the exits
// the brief block shows, not only the stored ones: the hatch's D is unknown on
// the map and is probed.
func TestMapScanProbesAMutableExitShownByABriefBlock(t *testing.T) {
	tag1, tag2 := 1, 2
	rooms := []storage.Room{
		{Zone: "Г", X: 0, Y: 0, L: 0, Tag: &tag1, Hint: "Сторожка шуврина", Desc: "Тесная сторожка, пахнет жмыхорой.", Exits: "E", EDirs: `["E"]`, Doors: `[]`},
		{Zone: "Г", X: 0, Y: 1, L: 0, Tag: &tag2, Hint: "Склад жмыхоры", Desc: "Ящики жмыхоры стоят до потолка, в полу люк.", Exits: "W", EDirs: `["W"]`, Doors: `[]`, MutableExits: `["D"]`},
	}
	tr := mapper.NewTracker(buildTestMapIndex(7, rooms))
	tr.Anchor(mapper.Coord{Zone: "Г"})
	tr.PushMove("E")
	brief := mapper.RoomEvent{Hint: "Склад жмыхоры", Exits: "W D", Brief: true, NoColumn: true}
	if pos, _ := tr.Reconcile(brief); pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Г", Y: 1}) || !pos.EventDescribesCell {
		t.Fatalf("brief step through the hatch = %+v", pos)
	}
	s := &Session{
		mapTracker:  tr,
		mapDetector: mapper.NewSpecDetector(mapper.BuiltinRMUD(), mapper.DetectorInfo{Key: "rmud"}),
		lastRoom:    brief, lastRoomOK: true,
		mapRecordingMode: MapRecordingArmed, mapRecordingEpoch: 1, done: make(chan struct{}),
	}
	job, ok := s.prepareMapScanLocked()
	if !ok || !job.unknown["D"] || len(job.unknown) != 1 {
		t.Fatalf("scan job ok=%v unknown=%v, want only the hatch's D", ok, job.unknown)
	}
}

func TestMapRecordingAutoScanIsOneShotAndMovementFencesLateOutput(t *testing.T) {
	s, conn, messages := scanHarness(t)
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })

	// A repeated room observation does not re-probe the same frontier.
	s.scheduleMapScan()
	time.Sleep(10 * time.Millisecond)
	if got := conn.String(); got != "scan\n" {
		t.Fatalf("duplicate scan writes: %q", got)
	}

	// Once movement is accepted, the old room's response must not paint hints on
	// the destination.
	s.observeOutgoingMove("e", "input")
	s.observeIncomingLine("На востоке: stale.", "На востоке: stale.")
	s.observeIncomingLine("", "")
	for _, msg := range messages.snapshot() {
		if msg.Type == "room_scan" && len(msg.RoomScan) > 0 {
			t.Fatalf("late scan leaked after movement: %+v", msg)
		}
	}
}

func TestMapRecordingAutoScanRunsAgainAfterLeavingAndReturning(t *testing.T) {
	tagA, tagB := 1, 2
	rooms := []storage.Room{
		{Zone: "Z", X: 0, Y: 0, L: 0, Tag: &tagA, Hint: "A", Desc: "a", Exits: "E U", EDirs: `["E","U"]`, Doors: `[]`},
		{Zone: "Z", X: 0, Y: 1, L: 0, Tag: &tagB, Hint: "B", Desc: "b", Exits: "W", EDirs: `["W"]`, Doors: `[]`},
	}
	s, conn, _ := scanHarness(t)
	s.mapTracker = mapper.NewTracker(buildTestMapIndex(7, rooms))
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z"})
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })
	s.observeIncomingLine("Наверху: башня.", "Наверху: башня.")
	s.observeIncomingLine("", "")

	visit := func(command, dir string, ev mapper.RoomEvent) {
		t.Helper()
		s.mapMu.Lock()
		s.mapTracker.PushMove(dir)
		s.recordAcceptedMapMoveLocked(command, dir, "input", nil)
		pos, _ := s.mapTracker.Reconcile(ev)
		s.cancelAcceptedMapMoveLocked()
		s.mapMu.Unlock()
		if !pos.Valid || pos.Confidence != mapper.Green {
			t.Fatalf("%s landed at %+v", command, pos)
		}
	}
	visit("e", "E", mapper.RoomEvent{Hint: "B", Desc: "b", Exits: "W"})
	// B has no frontier, so it deliberately sends no scan.
	s.scheduleMapScan()
	time.Sleep(10 * time.Millisecond)
	if got := conn.String(); got != "scan\n" {
		t.Fatalf("fully mapped B sent scan: %q", got)
	}
	visit("w", "W", mapper.RoomEvent{Hint: "A", Desc: "a", Exits: "E U"})
	s.scheduleMapScan()
	waitFor(t, func() bool { return conn.String() == "scan\nscan\n" })
}

func TestMapRecordingAutoScanStartsAfterReturnedRoomBoundary(t *testing.T) {
	tagA, tagB := 1, 2
	rooms := []storage.Room{
		{Zone: "Z", X: 0, Y: 0, L: 0, Tag: &tagA, Hint: "A", Desc: "a", Exits: "E U", EDirs: `["E","U"]`, Doors: `[]`},
		{Zone: "Z", X: 0, Y: 1, L: 0, Tag: &tagB, Hint: "B", Desc: "b", Exits: "W", EDirs: `["W"]`, Doors: `[]`},
	}
	s, conn, messages := scanHarness(t)
	s.mapTracker = mapper.NewTracker(buildTestMapIndex(7, rooms))
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z"})
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })
	s.observeIncomingLine("Наверху: initial.", "Наверху: initial.")
	s.observeIncomingLine("", "")

	feedRoom := func(command string, lines ...string) {
		t.Helper()
		s.observeOutgoingMove(command, "input")
		for _, line := range lines {
			s.observeIncomingLine(line, line)
		}
	}
	// RMUD's full-mode blocks carry the minimap column; a block without one is
	// not recordable and would stop OBS.
	feedRoom("e", "B", ".[*]..      b", "[ Exits: W ]", "")
	feedRoom("w", "A", ".[*]..      a", "[ Exits: E U ]")
	time.Sleep(10 * time.Millisecond)
	if got := conn.String(); got != "scan\n" {
		t.Fatalf("scan written before returned room boundary: %q", got)
	}

	// RMUD terminates the room block after the exits event. This blank belongs
	// to the room, not to the scan command that was just scheduled.
	s.observeIncomingLine("", "")
	waitFor(t, func() bool { return conn.String() == "scan\nscan\n" })
	s.observeIncomingLine("Наверху: returned frontier.", "Наверху: returned frontier.")
	s.observeIncomingLine("", "")

	for _, msg := range messages.snapshot() {
		if msg.Type == "room_scan" && len(msg.RoomScan) == 1 && msg.RoomScan[0].Hint == "returned frontier." {
			return
		}
	}
	t.Fatalf("returned room scan was lost at its trailing boundary: %+v", messages.snapshot())
}

func TestAutorecordScanRendezvousHandlesBothCommitBoundaryOrders(t *testing.T) {
	for _, boundaryFirst := range []bool{false, true} {
		name := "commit-before-boundary"
		if boundaryFirst {
			name = "boundary-before-commit"
		}
		t.Run(name, func(t *testing.T) {
			s, _, _ := scanHarness(t)
			job := mapAutorecordJob{Epoch: 7, Move: PendingMapMove{Sequence: 11}}
			s.mapMu.Lock()
			s.mapRecordingMode = MapRecordingRecording
			s.mapRecordingEpoch = job.Epoch
			s.reserveMapAutorecordBoundaryLocked(job.Epoch, job.Move.Sequence)
			if boundaryFirst {
				s.noteMapAutorecordBoundaryLocked("")
			}
			immediate := s.prepareMapScanAfterAutorecordLocked(job)
			deferred := s.mapScanAfterBoundary
			s.mapMu.Unlock()

			if boundaryFirst {
				if immediate == nil || deferred != nil {
					t.Fatalf("boundary-first scan immediate=%v deferred=%v, want immediate only", immediate != nil, deferred != nil)
				}
				return
			}
			if immediate != nil || deferred == nil {
				t.Fatalf("commit-first scan immediate=%v deferred=%v, want deferred only", immediate != nil, deferred != nil)
			}
			s.mapMu.Lock()
			released := s.takeMapScanAfterRoomBoundaryLocked("")
			s.mapMu.Unlock()
			if released == nil || released.token != deferred.token {
				t.Fatalf("boundary did not release reserved scan: released=%+v deferred=%+v", released, deferred)
			}
		})
	}
}

func TestMapRecordingAutoScanBlankResponseClosesCapture(t *testing.T) {
	s, conn, messages := scanHarness(t)
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })

	// An empty scan result is still a complete response. A direction-shaped
	// ordinary line arriving later must not be attached to the old request.
	s.observeIncomingLine("", "")
	s.observeIncomingLine("На востоке: обычный игровой текст.", "На востоке: обычный игровой текст.")
	s.observeIncomingLine("", "")
	for _, msg := range messages.snapshot() {
		if msg.Type == "room_scan" {
			t.Fatalf("blank scan captured a later line: %+v", msg)
		}
	}
}

// The other half of the contract is pinned by
// TestMapRecordingAutoScanEndsAtAPushedRoomBlockAndHandsItToTheDetector: only
// the format's exits line ends the window early.
func TestMapRecordingAutoScanKeepsItsWholeReplyFromTheDetectorAndCancelsOnOutboundCommand(t *testing.T) {
	s, conn, messages := scanHarness(t)
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })

	spy := &scanFeedSpy{}
	s.mapMu.Lock()
	s.mapDetector = spy
	s.mapMu.Unlock()
	store := newTestStore(t)
	s.store = store
	s.sessionID = 1
	s.vm = vm.New(store, 1)
	if err := s.SendCommand("look", "scheduler"); err != nil {
		t.Fatal(err)
	}
	if got := conn.String(); got != "scan\nlook\n" {
		t.Fatalf("writes = %q", got)
	}

	// The scan response is discarded after another outbound command, and every
	// line through its blank boundary — direction lines and what the MUD
	// interleaves alike — stays outside the room detector.
	for _, line := range []string{"На востоке: stale scan.", "Шуршун дремлет здесь.", ""} {
		s.observeIncomingLine(line, line)
	}
	if spy.feeds != 0 {
		t.Fatalf("scan response reached room detector %d times", spy.feeds)
	}
	for _, msg := range messages.snapshot() {
		if msg.Type == "room_scan" {
			t.Fatalf("cancelled scan was published: %+v", msg)
		}
	}

	s.observeIncomingLine("ordinary room parser input", "ordinary room parser input")
	if spy.feeds != 1 {
		t.Fatalf("detector did not resume after boundary, feeds=%d", spy.feeds)
	}
}

func TestRoomScanSnapshotRequiresExactGreenRoomEvidence(t *testing.T) {
	s, conn, _ := scanHarness(t)
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })
	s.observeIncomingLine("На востоке: тропа.", "На востоке: тропа.")
	s.observeIncomingLine("", "")
	if _, ok := s.RoomScanSnapshot(); !ok {
		t.Fatal("green scan snapshot missing")
	}

	// Losing the index and explicitly retaining the same coordinate makes the
	// position valid/yellow. A reconnect must not revive exact-room scan evidence
	// in that state.
	s.mapMu.Lock()
	s.mapTracker.SetIndex(nil)
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z"})
	s.mapMu.Unlock()
	if scan, ok := s.RoomScanSnapshot(); ok {
		t.Fatalf("yellow position replayed scan: %+v", scan)
	}
}

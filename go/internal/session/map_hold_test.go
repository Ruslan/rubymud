package session

import (
	"strings"
	"sync"
	"testing"
	"time"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

// The death-trap guard's hold (map_hold.go), on the dtGuardHarness geometry:
// the cellar (0,0) exits S to the grate (1,0), which exits N S E; the niche
// (1,1) exits W. The marked empty cell (0,1) is east of the cellar: a step E is
// deadly from the cellar and safe from the grate.

var (
	grateBlock  = mapper.RoomEvent{Hint: "Ржавая решётка", Desc: "b", Exits: "N S E"}
	cellarBlock = mapper.RoomEvent{Hint: "Сырой погреб", Desc: "a", Exits: "S"}
	nicheBlock  = mapper.RoomEvent{Hint: "Тёплая ниша", Desc: "c", Exits: "W"}
)

// mudAnswers feeds room blocks to the session as the MUD's replies, one per
// incoming line.
func (h dtGuardHarness) mudAnswers(events ...mapper.RoomEvent) {
	h.s.mapMu.Lock()
	h.s.mapDetector = &queuedWalkDetector{events: events}
	h.s.mapMu.Unlock()
	for range events {
		h.s.processLine("—")
	}
}

func (h dtGuardHarness) holdNotices(t *testing.T, needle string) int {
	t.Helper()
	logs, err := h.store.RecentLogs(h.s.sessionID, 50)
	if err != nil {
		t.Fatalf("RecentLogs: %v", err)
	}
	n := 0
	for _, entry := range logs {
		if strings.Contains(entry.PlainText, needle) {
			n++
		}
	}
	return n
}

// waitHoldReleased waits until the hold has let out what it may of its queue
// and is gone: a timer or a reply ends the wait on another goroutine, writes
// its notice, and only then sends the line's remaining commands.
func (h dtGuardHarness) waitHoldReleased(t *testing.T) {
	t.Helper()
	waitForWithin(t, 3*time.Second, func() bool {
		h.s.holdMu.Lock()
		defer h.s.holdMu.Unlock()
		return h.s.hold == nil
	})
}

func newHoldHarness(t *testing.T) dtGuardHarness {
	h := newDTGuardHarness(t)
	h.markDT(t, 0, 1, true)
	h.anchor(0, 0)
	h.conn.Reset()
	return h
}

// Walking away from the trap and turning: e is deadly only if the unanswered s
// failed, so it waits for s and then goes, and the rest of the line follows in
// order. Nothing is refused.
func TestDTHoldReleasesALineOnceTheStepIsConfirmed(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e;смотреть;w", "input")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("before the reply: sent %q, want only s (e and the rest held)", got)
	}
	if h.holdNotices(t, "Waiting for the previous step") != 1 {
		t.Fatal("the hold notice is missing")
	}
	h.mudAnswers(grateBlock)
	if got := h.conn.String(); got != "s\ne\nсмотреть\nw\n" {
		t.Fatalf("after s was confirmed: sent %q, want the whole line in order", got)
	}
	if n := h.notices(t); len(n) != 0 {
		t.Fatalf("nothing is refused: %q", n)
	}
}

// refusingDetector recognises one move-refusal line, as a format does.
type refusingDetector struct {
	queuedWalkDetector
	refusal string
}

func (d *refusingDetector) IsMoveRefusal(stripped string) bool { return stripped == d.refusal }

// s is refused with a reply the format knows: the held e is judged from the
// cellar, refused with the notice, and never reaches the MUD.
func TestDTHoldRefusesTheStepWhenTheEarlierOneFailed(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e;смотреть", "input")
	h.s.mapMu.Lock()
	h.s.mapDetector = &refusingDetector{refusal: "Решётка заперта."}
	h.s.mapMu.Unlock()
	h.s.processLine("Решётка заперта.")
	if got := h.conn.String(); got != "s\nсмотреть\n" {
		t.Fatalf("sent %q, want s, then the look without e", got)
	}
	if n := h.notices(t); len(n) != 1 || !strings.Contains(n[0], "east") {
		t.Fatalf("notices %q, want the refusal of e", n)
	}
}

// s fails and the MUD shows the cellar again without a known refusal: the
// tracker loses the position, and the held line is dropped, not sent blind.
func TestDTHoldDropsTheLineWhenThePositionIsLost(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e", "input")
	h.mudAnswers(cellarBlock)
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("sent %q, want only s", got)
	}
	if h.holdNotices(t, "The map position is lost") != 1 {
		t.Fatal("the dropped-on-lost notice is missing")
	}
}

// The MUD answers s with a refusal the format does not know: the queue never
// drains and the hold times out. e and the line's other step w are dropped and
// never sent; the line's look still goes, in its place; the notice tells the
// player to look.
func TestDTHoldDropsTheLineWhenAnUnknownReplyLeavesTheStepUnanswered(t *testing.T) {
	h := newHoldHarness(t)
	h.s.dtHoldTimeout = 300 * time.Millisecond
	h.send(t, "s;e;смотреть;w", "input")
	h.s.processLine("Решётка не поддаётся.")
	waitForWithin(t, 3*time.Second, func() bool { return h.holdNotices(t, "not confirmed in time") == 1 })
	// The timer writes the notice first and then releases the rest of the line
	// (the look); wait until that release is over before reading the wire.
	h.waitHoldReleased(t)
	if got := h.conn.String(); got != "s\nсмотреть\n" {
		t.Fatalf("sent %q, want s, then only the look of the held line", got)
	}
	if h.holdNotices(t, "Type „look“ to confirm the position") != 1 {
		t.Fatal("the timeout notice must tell the player to look")
	}
	// The hold is over: a new command goes straight out.
	h.send(t, "зарубка", "input")
	if got := h.conn.String(); got != "s\nсмотреть\nзарубка\n" {
		t.Fatalf("after the timeout: sent %q", got)
	}
}

// lookingDetector answers room blocks in turn and knows смотреть as a look.
type lookingDetector struct{ queuedWalkDetector }

func (d *lookingDetector) IsLookCommand(command string) bool {
	return strings.TrimSpace(command) == "смотреть"
}

// After a timeout the unanswered s stays queued and would hold every later
// step again. A look the player types well after it goes out at once (it is
// not movement), is answered with the cellar, and clears the stale step: e is
// then judged from the cellar alone and refused at once, not held for another
// timeout.
func TestDTHoldALookClearsTheStaleStepAfterATimeout(t *testing.T) {
	h := newHoldHarness(t)
	h.s.dtHoldTimeout = 300 * time.Millisecond
	clock := h.trackerClock()
	h.s.mapMu.Lock()
	h.s.mapDetector = &lookingDetector{}
	h.s.mapMu.Unlock()
	h.send(t, "s;e", "input")
	h.s.processLine("Решётка не поддаётся.")
	waitForWithin(t, 3*time.Second, func() bool { return h.holdNotices(t, "not confirmed in time") == 1 })
	clock.advance(10 * time.Second)
	h.send(t, "смотреть", "input")
	h.mudAnswersWithLooks(cellarBlock)
	h.s.mapMu.Lock()
	pending := h.s.mapTracker.PendingCount()
	h.s.mapMu.Unlock()
	if pending != 0 {
		t.Fatalf("pending = %d after the look, want the stale step cleared", pending)
	}
	h.send(t, "e", "input")
	if got := h.conn.String(); got != "s\nсмотреть\n" {
		t.Fatalf("sent %q", got)
	}
	if n := h.notices(t); len(n) != 1 || !strings.Contains(n[0], "east") {
		t.Fatalf("notices %q, want e refused at once", n)
	}
}

// A look that clears the queue a held step waits for does not release it: the
// look proves the earlier steps were refused, not confirmed. The held step is
// cancelled with a notice; the player repeats it.
func TestDTHoldIsNotReleasedByALookThatClearsTheQueue(t *testing.T) {
	h := newHoldHarness(t)
	clock := h.trackerClock()
	h.s.mapMu.Lock()
	h.s.mapDetector = &lookingDetector{}
	h.s.mapMu.Unlock()
	h.send(t, "s;e", "input")
	clock.advance(10 * time.Second)
	h.send(t, "смотреть", "input")
	h.mudAnswersWithLooks(cellarBlock)
	if got := h.conn.String(); got != "s\nсмотреть\n" {
		t.Fatalf("sent %q", got)
	}
	if h.holdNotices(t, "confirmed by a look") != 1 {
		t.Fatal("the held step must be cancelled with the look notice")
	}
	if n := h.notices(t); len(n) != 0 {
		t.Fatalf("the held step must not be released and judged: %q", n)
	}
}

// A look sent while the first queued move is still in flight never takes that
// move's own block — into a neighbour printing the same text — for its answer:
// the held step stays held instead of going out from the wrong cell.
func TestDTHoldIsNotReleasedByAMovesOwnBlockAfterALook(t *testing.T) {
	for _, bMapped := range []bool{true, false} {
		h := newCellHarness(t, bMapped)
		h.s.mapMu.Lock()
		h.s.mapDetector = &lookingDetector{}
		h.s.mapMu.Unlock()
		h.send(t, "n;n", "input")
		h.send(t, "e", "input")
		h.send(t, "смотреть", "input")
		// The first n lands in B, whose door east is closed: it prints A's text.
		h.mudAnswersWithLooks(mapper.RoomEvent{Hint: "Келья", Desc: "d", Exits: "N S"})
		if got := h.conn.String(); got != "n\nn\nсмотреть\n" {
			t.Fatalf("B mapped=%v: sent %q, e must stay held", bMapped, got)
		}
	}
}

// newCellHarness: cells of a monastery. A (2,0) and B (1,0) print the same
// text when B's door east is closed; C (0,0) is a hall; the trap lies east of
// B, at (1,1). The player stands in A.
func newCellHarness(t *testing.T, bMapped bool) dtGuardHarness {
	t.Helper()
	store := newProfileTestStore(t)
	rec, err := store.CreateSession("t", "127.0.0.1", 4000)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureSessionProfiles(rec.ID, "t"); err != nil {
		t.Fatal(err)
	}
	rooms := []storage.Room{
		{Zone: "Z", X: 2, Y: 0, L: 0, Tag: intPtr(1), Hint: "Келья", Desc: "d", Exits: "N S", EDirs: `["N","S"]`, Doors: "[]"},
		{Zone: "Z", X: 0, Y: 0, L: 0, Tag: intPtr(3), Hint: "Зал", Desc: "z", Exits: "S", EDirs: `["S"]`, Doors: "[]"},
		{Zone: "Z", X: 3, Y: 0, L: 0, Tag: intPtr(4), Hint: "Двор", Desc: "y", Exits: "N", EDirs: `["N"]`, Doors: "[]"},
	}
	if bMapped {
		rooms = append(rooms, storage.Room{Zone: "Z", X: 1, Y: 0, L: 0, Tag: intPtr(2), Hint: "Келья", Desc: "d", Exits: "N S E", EDirs: `["N","S","E"]`, Doors: "[]", MutableExits: `["E"]`})
	}
	setID, err := store.CreateMapSet(storage.MapSetInput{Name: "cells", RoomCount: len(rooms), ZoneCount: 1, Rooms: rooms})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetActiveMapSetID(rec.ID, setID); err != nil {
		t.Fatal(err)
	}
	conn := &recordingConn{}
	v := vm.New(store, rec.ID)
	if err := v.Reload(); err != nil {
		t.Fatal(err)
	}
	s := &Session{sessionID: rec.ID, store: store, conn: conn, vm: v, clients: map[int]clientSink{}}
	s.mapTracker = mapper.NewTracker(s.buildActiveIndex())
	var mu sync.Mutex
	var msgs []ServerMsg
	s.AttachClient("test", func(msg ServerMsg) error { mu.Lock(); msgs = append(msgs, msg); mu.Unlock(); return nil })
	h := dtGuardHarness{s: s, conn: conn, store: store, setID: setID, mu: &mu, msgs: &msgs}
	h.markDT(t, 1, 1, true)
	h.anchor(2, 0)
	conn.Reset()
	return h
}

// testClock is a tracker clock a test moves by hand.
type testClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

func (h dtGuardHarness) trackerClock() *testClock {
	c := &testClock{at: time.Now()}
	h.s.mapMu.Lock()
	h.s.mapTracker.SetClock(c.now)
	h.s.mapMu.Unlock()
	return c
}

// mudAnswersWithLooks is mudAnswers with a detector that knows смотреть.
func (h dtGuardHarness) mudAnswersWithLooks(events ...mapper.RoomEvent) {
	h.s.mapMu.Lock()
	h.s.mapDetector = &lookingDetector{queuedWalkDetector{events: events}}
	h.s.mapMu.Unlock()
	for range events {
		h.s.processLine("—")
	}
}

// A trigger's non-movement command (a heal) and a typed look are not held
// behind another line's held step: only movement keeps its order.
func TestDTHoldLetsOtherLinesNonMovementThrough(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e", "input")
	if err := h.s.sendTriggerCommand("cast heal", 0, "main"); err != nil {
		t.Fatal(err)
	}
	h.send(t, "смотреть", "input")
	if got := h.conn.String(); got != "s\ncast heal\nсмотреть\n" {
		t.Fatalf("sent %q, want the heal and the look at once", got)
	}
	h.mudAnswers(grateBlock)
	if got := h.conn.String(); got != "s\ncast heal\nсмотреть\ne\n" {
		t.Fatalf("sent %q, want e released after s was confirmed", got)
	}
}

// MCP: no reply at all; the call returns once the hold timed out and says
// honestly what was sent and what was not.
func TestDTHoldTimeoutIsReportedToMCP(t *testing.T) {
	h := newHoldHarness(t)
	h.s.dtHoldTimeout = 300 * time.Millisecond
	report, err := h.s.SendMCPCommandReport("s;e")
	if err != nil {
		t.Fatalf("SendMCPCommandReport: %v", err)
	}
	if len(report.Sent) != 1 || report.Sent[0] != "s" || report.Refused != 1 || report.Held != 0 {
		t.Fatalf("report = %+v, want s sent and e not", report)
	}
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("sent %q", got)
	}
}

// Movement typed while a line is held queues behind it and keeps the order;
// one "queued" notice per hold, however many lines queue.
func TestDTHoldKeepsTheOrderOfMovementTypedMeanwhile(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e;w", "input")
	h.send(t, "n", "key")
	h.send(t, "n", "input")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("before the reply: sent %q", got)
	}
	if n := h.holdNotices(t, "is queued"); n != 1 {
		t.Fatalf("queued notices = %d, want one per hold", n)
	}
	h.mudAnswers(grateBlock)
	// e and w go; the first n is deadly if e failed and w landed (n from the
	// niche's west neighbour... (0,1) north of the niche): held again.
	if got := h.conn.String(); got != "s\ne\nw\n" {
		t.Fatalf("sent %q, want the held line in order", got)
	}
	h.mudAnswers(nicheBlock, grateBlock)
	if got := h.conn.String(); got != "s\ne\nw\nn\nn\n" {
		t.Fatalf("sent %q, want the typed n's after e and w were confirmed", got)
	}
}

// A disconnect drops what is held, with a notice; nothing is sent later.
func TestDTHoldIsDroppedOnDisconnect(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e;смотреть", "input")
	if err := h.s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if h.holdNotices(t, "the connection closed") != 1 {
		t.Fatal("the dropped-on-disconnect notice is missing")
	}
	h.mudAnswers(grateBlock)
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("sent %q after the disconnect", got)
	}
}

// A mark change drops the hold: the held step was judged against old marks.
func TestDTHoldIsDroppedWhenAMarkChanges(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e", "input")
	h.markDT(t, 2, 0, true)
	if h.holdNotices(t, "a death-trap mark changed") != 1 {
		t.Fatal("the dropped-on-mark notice is missing")
	}
	h.mudAnswers(grateBlock)
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("sent %q", got)
	}
}

// The permission is read when the held step is judged: armed from the map pane
// while e waits, e goes into the trap after the refused s and spends it;
// armed and withdrawn while it waits, e is refused.
func TestDTHoldJudgesThePermissionWhenReleased(t *testing.T) {
	for _, tc := range []struct {
		name   string
		disarm bool
		want   string
	}{{"armed", false, "s\ne\n"}, {"withdrawn", true, "s\n"}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHoldHarness(t)
			h.send(t, "s;e", "input")
			h.s.SetDeathTrapStepAllowed(true)
			if tc.disarm {
				h.s.SetDeathTrapStepAllowed(false)
			}
			h.s.mapMu.Lock()
			h.s.mapDetector = &refusingDetector{refusal: "Решётка заперта."}
			h.s.mapMu.Unlock()
			h.s.processLine("Решётка заперта.")
			if got := h.conn.String(); got != tc.want {
				t.Fatalf("sent %q, want %q", got, tc.want)
			}
			if h.s.DeathTrapStepAllowed() {
				t.Fatal("the permission must be spent or withdrawn")
			}
		})
	}
}

func waitForWithin(t *testing.T, limit time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A map walk cannot start while the steps a held one waits for are unconfirmed
// (it refuses with a pending confirmation), so it never overtakes the held
// line; the line is released when they are. (planMapWalk also drops any hold
// once a walk is planned.)
func TestDTHoldIsNotOvertakenByAMapWalk(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e", "input")
	if st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 1, Y: 1, L: 0}); st.Active {
		t.Fatalf("a walk started over unconfirmed steps: %+v", st)
	}
	h.mudAnswers(grateBlock)
	if got := h.conn.String(); got != "s\ne\n" {
		t.Fatalf("sent %q, want the held line released", got)
	}
}

// A passage command is held the same way: the grate's traversal phrase into the
// marked niche, after an unanswered n that may yet be refused. Refused it is,
// and the phrase is then judged from the grate and refused too.
func TestDTHoldAppliesToPassageCommands(t *testing.T) {
	h := newDTGuardHarness(t)
	phrase := "протиснуться в нишу"
	if _, found, err := h.store.ApplyTopologyOp(h.setID, storage.TopologyOp{
		Kind: storage.TopoSetEdgeAttrs, Zone: "Z", X: 1, Y: 0, L: 0, Dir: "E",
		Attrs: storage.EdgeAttrPatch{Phrase: &phrase},
	}); err != nil || !found {
		t.Fatalf("set phrase: found=%v err=%v", found, err)
	}
	h.s.reloadPreservingPosition()
	h.markDT(t, 1, 1, true)
	h.anchor(1, 0)
	h.conn.Reset()
	h.send(t, "n;"+phrase, "input")
	if got := h.conn.String(); got != "n\n" {
		t.Fatalf("before the reply: sent %q, want the phrase held", got)
	}
	if h.hasLog(t, "Death trap behind \"протиснуться в нишу\" — command not sent.") {
		t.Fatal("the phrase was refused before n was answered; it must be held")
	}
	h.s.mapMu.Lock()
	h.s.mapDetector = &refusingDetector{refusal: "Люк закрыт."}
	h.s.mapMu.Unlock()
	h.s.processLine("Люк закрыт.")
	if got := h.conn.String(); got != "n\n" {
		t.Fatalf("sent %q, the phrase into the trap must not go", got)
	}
	if !h.hasLog(t, "Death trap behind \"протиснуться в нишу\" — command not sent.") {
		t.Fatal("the passage refusal notice is missing")
	}
}

// A manual step during a map walk stops the walk (or meets the barrier while a
// hop is in flight), exactly as without the hold; it is never held behind the
// walk.
func TestDTHoldNeverHoldsAStepBehindAWalk(t *testing.T) {
	h := newHoldHarness(t)
	st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 1, Y: 1, L: 0})
	if !st.Active {
		t.Fatalf("precondition: the walk must start, got %+v", st)
	}
	err := h.s.SendCommand("e", "input")
	if !IsMapWalkManualBarrier(err) {
		t.Fatalf("manual e during the walk's hop: err=%v, want the barrier", err)
	}
	h.s.holdMu.Lock()
	held := h.s.hold != nil
	h.s.holdMu.Unlock()
	if held {
		t.Fatal("a step during a walk must not be held")
	}
	if snap, ok := h.s.MapWalkSnapshot(); ok && snap.Active && snap.State != "stopping" {
		t.Fatalf("the walk must be stopping: %+v", snap)
	}
}

// A release that meets the barrier (another movement holds the hop slot) keeps
// the step held at the head; it is not a disconnect.
func TestDTHoldReleaseThatMeetsTheBarrierKeepsWaiting(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e", "input")
	h.s.mapWalkMu.Lock()
	h.s.manualMoveReserved = true
	h.s.mapWalkMu.Unlock()
	h.mudAnswers(grateBlock)
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("sent %q", got)
	}
	if h.holdNotices(t, "the connection closed") != 0 {
		t.Fatal("a barrier is not a disconnect")
	}
	h.s.mapWalkMu.Lock()
	h.s.manualMoveReserved = false
	h.s.mapWalkMu.Unlock()
	h.s.pokeHold()
	if got := h.conn.String(); got != "s\ne\n" {
		t.Fatalf("sent %q, want e once the slot is free", got)
	}
}

// The reply that drains the queue may be read while the step is being judged,
// before the wait starts: the wait looks once more and releases the step.
func TestDTHoldDoesNotMissADrainBeforeTheWaitStarts(t *testing.T) {
	h := newHoldHarness(t)
	h.s.dtHoldTimeout = 5 * time.Second
	h.send(t, "s", "input")
	h.mudAnswers(grateBlock)
	b := newInputBatch("input", false)
	h.s.holdOutgoing(b, outgoing{text: "e"})
	b.finishPass(h.s)
	if got := h.conn.String(); got != "s\ne\n" {
		t.Fatalf("sent %q, want e released at once", got)
	}
}

// A drain without an incoming line — the player re-anchors — releases the step.
func TestDTHoldIsReleasedByAReAnchor(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e", "input")
	if ok, _ := h.s.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 1, Y: 0, L: 0}); !ok {
		t.Fatal("anchor failed")
	}
	if got := h.conn.String(); got != "s\ne\n" {
		t.Fatalf("sent %q, want e released by the anchor", got)
	}
}

// Any other drain is found by the wait's own poll.
func TestDTHoldPollsForADrainWithoutALine(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e", "input")
	h.anchor(1, 0) // straight on the tracker: no line, no poke
	waitForWithin(t, 2*time.Second, func() bool { return h.conn.String() == "s\ne\n" })
}

// A timer of an earlier wait never drops a later one.
func TestDTHoldStaleTimerDoesNotDropAFreshHold(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e", "input")
	h.s.holdMu.Lock()
	oldGen := h.s.hold.gen
	h.s.holdMu.Unlock()
	h.mudAnswers(grateBlock) // e released
	h.anchor(0, 0)
	h.conn.Reset()
	h.send(t, "s;e", "input") // a fresh hold
	h.s.expireHold(oldGen)
	h.s.holdMu.Lock()
	alive := h.s.hold != nil && h.s.hold.waiting
	h.s.holdMu.Unlock()
	if !alive {
		t.Fatal("a stale timer dropped the fresh hold")
	}
}

// A line whose hold ended on a disconnect sends nothing more, even of what it
// was still dispatching.
func TestDTHoldDisconnectedLineSendsNothingMore(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s", "input")
	b := newInputBatch("input", false)
	h.s.holdOutgoing(b, outgoing{text: "e"})
	h.s.clearHold(appi18n.MapperDTHoldReasonDisconnect)
	if err := h.s.dispatchOutgoing(b, outgoing{text: "зарубка"}, false); err != nil {
		t.Fatal(err)
	}
	b.finishPass(h.s)
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("sent %q, the cancelled line must send nothing more", got)
	}
}

// A map without death traps pays nothing for the guard: judging a step with a
// long queue does not even list where the queue may lead.
func TestDTGuardCostsNothingOnAMapWithoutTraps(t *testing.T) {
	h := newDTGuardHarness(t) // no marks
	h.s.mapMu.Lock()
	defer h.s.mapMu.Unlock()
	for i := 0; i < 64; i++ {
		h.s.mapTracker.PushMove([]string{"N", "S", "E", "W"}[i%4])
	}
	if allocs := testing.AllocsPerRun(10, func() { h.s.stepRiskLocked("E") }); allocs != 0 {
		t.Fatalf("stepRiskLocked allocated %.0f times on a map without traps", allocs)
	}
}

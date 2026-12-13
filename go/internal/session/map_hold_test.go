package session

import (
	"strings"
	"testing"
	"time"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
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
// drains, the hold times out, e is dropped and never sent.
func TestDTHoldDropsTheLineWhenAnUnknownReplyLeavesTheStepUnanswered(t *testing.T) {
	h := newHoldHarness(t)
	h.s.dtHoldTimeout = 300 * time.Millisecond
	h.send(t, "s;e;смотреть", "input")
	h.s.processLine("Решётка не поддаётся.")
	waitForWithin(t, 3*time.Second, func() bool { return h.holdNotices(t, "not confirmed in time") == 1 })
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("sent %q, want only s", got)
	}
	// The hold is over: a new command goes straight out.
	h.send(t, "смотреть", "input")
	if got := h.conn.String(); got != "s\nсмотреть\n" {
		t.Fatalf("after the timeout: sent %q", got)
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

// Input typed while a line is held queues behind it and keeps the order.
func TestDTHoldKeepsTheOrderOfInputTypedMeanwhile(t *testing.T) {
	h := newHoldHarness(t)
	h.send(t, "s;e;w", "input")
	h.send(t, "смотреть", "key")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("before the reply: sent %q", got)
	}
	if h.holdNotices(t, "is queued") != 1 {
		t.Fatal("the queued notice is missing")
	}
	h.mudAnswers(grateBlock)
	if got := h.conn.String(); got != "s\ne\nw\nсмотреть\n" {
		t.Fatalf("sent %q, want the held line, then the typed command", got)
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

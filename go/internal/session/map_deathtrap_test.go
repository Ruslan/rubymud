package session

import (
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

// The death-trap move guard (map_deathtrap.go): a step the player sends by
// hand into a cell with effective DT is not written to the MUD, from every
// source, and the one-step permission lets exactly the next step through.
//
// Invented geometry (S = x+1, N = x-1, E = y+1):
//
//	(0,0) «Сырой погреб»   exits S
//	(1,0) «Ржавая решётка» exits N S E
//	(1,1) «Тёплая ниша»    exits W
//	(2,0) nothing recorded — the unknown neighbour south of the grate.

type dtGuardHarness struct {
	s     *Session
	conn  *recordingConn
	store *storage.Store
	setID int64
	mu    *sync.Mutex
	msgs  *[]ServerMsg
}

func newDTGuardHarness(t *testing.T) dtGuardHarness {
	t.Helper()
	return newDTGuardHarnessWithRooms(t, []storage.Room{
		{Zone: "Z", X: 0, Y: 0, L: 0, Tag: intPtr(1), Hint: "Сырой погреб", Desc: "a", Exits: "S", EDirs: `["S"]`, Doors: "[]"},
		{Zone: "Z", X: 1, Y: 0, L: 0, Tag: intPtr(2), Hint: "Ржавая решётка", Desc: "b", Exits: "N S E", EDirs: `["N","S","E"]`, Doors: "[]"},
		{Zone: "Z", X: 1, Y: 1, L: 0, Tag: intPtr(3), Hint: "Тёплая ниша", Desc: "c", Exits: "W", EDirs: `["W"]`, Doors: "[]"},
	})
}

// newDTGuardHarnessWithRooms is the harness on another map of zone "Z",
// anchored at (1,0).
func newDTGuardHarnessWithRooms(t *testing.T, rooms []storage.Room) dtGuardHarness {
	t.Helper()
	store := newProfileTestStore(t)
	rec, err := store.CreateSession("t", "127.0.0.1", 4000)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := store.EnsureSessionProfiles(rec.ID, "t"); err != nil {
		t.Fatalf("EnsureSessionProfiles: %v", err)
	}
	setID, err := store.CreateMapSet(storage.MapSetInput{
		Name: "dt-guard", RoomCount: len(rooms), ZoneCount: 1, Rooms: rooms,
	})
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	if err := store.SetActiveMapSetID(rec.ID, setID); err != nil {
		t.Fatalf("SetActiveMapSetID: %v", err)
	}
	conn := &recordingConn{}
	v := vm.New(store, rec.ID)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	s := &Session{sessionID: rec.ID, store: store, conn: conn, vm: v, clients: map[int]clientSink{}}
	s.mapTracker = mapper.NewTracker(s.buildActiveIndex())
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z", X: 1, Y: 0, L: 0})
	var mu sync.Mutex
	var msgs []ServerMsg
	s.AttachClient("test", func(msg ServerMsg) error {
		mu.Lock()
		msgs = append(msgs, msg)
		mu.Unlock()
		return nil
	})
	return dtGuardHarness{s: s, conn: conn, store: store, setID: setID, mu: &mu, msgs: &msgs}
}

// markDT writes the annotation and applies it to the live index, as the REST
// endpoint and mud_room_annotate do.
func (h dtGuardHarness) markDT(t *testing.T, x, y int, dt bool) {
	t.Helper()
	if _, err := h.store.UpsertRoomAnnotation(h.setID, "Z", x, y, 0, storage.AnnotationFields{DT: &dt}); err != nil {
		t.Fatalf("UpsertRoomAnnotation: %v", err)
	}
	h.s.ApplyAnnotationDT("Z", x, y, 0, dt)
}

func (h dtGuardHarness) anchor(x, y int) {
	h.s.mapMu.Lock()
	h.s.mapTracker.Anchor(mapper.Coord{Zone: "Z", X: x, Y: y, L: 0})
	h.s.mapMu.Unlock()
}

func (h dtGuardHarness) send(t *testing.T, command, source string) {
	t.Helper()
	if err := h.s.SendCommand(command, source); err != nil {
		t.Fatalf("SendCommand(%q, %s): %v", command, source, err)
	}
}

func (h dtGuardHarness) notices(t *testing.T) []string {
	t.Helper()
	logs, err := h.store.RecentLogs(h.s.sessionID, 50)
	if err != nil {
		t.Fatalf("RecentLogs: %v", err)
	}
	var out []string
	for _, entry := range logs {
		if strings.Contains(entry.PlainText, "Death trap") || strings.Contains(entry.PlainText, "смертельная ловушка") {
			out = append(out, entry.PlainText)
		}
	}
	return out
}

func (h dtGuardHarness) allowStates() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []bool
	for _, m := range *h.msgs {
		if m.Type == "map_dt_allow" && m.MapDTAllow != nil {
			out = append(out, *m.MapDTAllow)
		}
	}
	return out
}

func TestDTGuardRefusesAStepIntoAMarkedUnknownCellFromEverySource(t *testing.T) {
	for _, source := range []string{"input", "hotkey", "scheduler", "mcp"} {
		t.Run(source, func(t *testing.T) {
			h := newDTGuardHarness(t)
			h.markDT(t, 2, 0, true)
			send := func(cmd string) {
				if source == "mcp" {
					if err := h.s.SendMCPCommand(cmd); err != nil {
						t.Fatalf("SendMCPCommand: %v", err)
					}
					return
				}
				h.send(t, cmd, source)
			}
			send("s")
			send("юг")
			if got := h.conn.String(); got != "" {
				t.Fatalf("a step into the marked cell reached the MUD: %q", got)
			}
			notices := h.notices(t)
			if len(notices) != 2 || !strings.Contains(notices[0], "Death trap to the south — step not sent") {
				t.Fatalf("guard notices = %q", notices)
			}
			var pending int
			h.s.WithMapTracker(func(tr *mapper.Tracker) { pending = tr.PendingCount() })
			if pending != 0 {
				t.Fatalf("a refused step entered the tracker queue: %d", pending)
			}
			send("n")
			if got := h.conn.String(); got != "n\n" {
				t.Fatalf("a safe step was not sent: %q", got)
			}
		})
	}
}

func TestDTGuardRefusesAliasAndTriggerSteps(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)
	h.send(t, "#alias {нырок} {s}", "input")
	h.send(t, "#action {^Пол дрожит$} {s}", "input")
	h.conn.Reset()

	h.send(t, "нырок", "input")
	if got := h.conn.String(); got != "" {
		t.Fatalf("alias step into the trap was sent: %q", got)
	}
	h.s.processLine("Пол дрожит")
	if got := h.conn.String(); got != "" {
		t.Fatalf("trigger step into the trap was sent: %q", got)
	}
	if got := len(h.notices(t)); got != 2 {
		t.Fatalf("want one notice per refused step, got %d", got)
	}
}

// Speedwalk, #N and ";" lists are separate commands after expansion: each is
// checked where the tracker predicts it, so the first step (into the safe
// grate) goes and the second (into the trap beyond) does not; the movement
// commands after a refused one are dropped too.
func TestDTGuardChecksEachExpandedStepAsTheTrackerPredictsIt(t *testing.T) {
	for _, line := range []string{"2s", "#2 s", "s;s;n"} {
		t.Run(line, func(t *testing.T) {
			h := newDTGuardHarness(t)
			h.markDT(t, 2, 0, true)
			h.anchor(0, 0)
			h.send(t, line, "input")
			// The refused step ends the line's movement: "s;s;n" does not go on to
			// send the n from wherever the player would then be.
			if got := h.conn.String(); got != "s\n" {
				t.Fatalf("%q sent %q, want only the first step", line, got)
			}
			if got := len(h.notices(t)); got != 1 {
				t.Fatalf("want exactly one refused step, got %d notices", got)
			}
			if line == "s;s;n" && !h.hasLog(t, "The other steps of the same line were not sent either (1).") {
				t.Fatal("the dropped rest of the line must be told")
			}
		})
	}
}

func TestDTGuardRefusesAnAnnotatedRoomAndAYellowPosition(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 1, 1, true) // the recorded niche east of the grate
	h.send(t, "e", "input")
	if got := h.conn.String(); got != "" {
		t.Fatalf("a step into an annotated room was sent: %q", got)
	}
	h.markDT(t, 1, 1, false)
	h.send(t, "e", "input")
	if got := h.conn.String(); got != "e\n" {
		t.Fatalf("after unmarking the step must go: %q", got)
	}

	// Yellow: anchored on a cell the map does not have, next to the mark.
	h2 := newDTGuardHarness(t)
	h2.markDT(t, 2, 0, true)
	h2.anchor(2, 1)
	var conf mapper.Confidence
	h2.s.WithMapTracker(func(tr *mapper.Tracker) { conf = tr.Position().Confidence })
	if conf != mapper.Yellow {
		t.Fatalf("precondition: want a yellow position, got %s", conf)
	}
	h2.send(t, "w", "input")
	if got := h2.conn.String(); got != "" {
		t.Fatalf("a yellow position still knows the step leads into the trap: %q", got)
	}
}

func TestDTGuardLetsTheStepThroughWhenThePositionIsLost(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)
	h.s.mapMu.Lock()
	h.s.mapTracker.Invalidate("lost")
	h.s.mapMu.Unlock()
	h.send(t, "s", "input")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("with a 🔴 position the guard cannot know and must not block: %q", got)
	}
	if got := len(h.notices(t)); got != 0 {
		t.Fatalf("no notice when the guard cannot know, got %d", got)
	}
}

func TestDTPermissionIsConsumedByTheNextStepWhateverItIs(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)

	// A non-movement command leaves it armed; an unrelated step spends it.
	h.s.SetDeathTrapStepAllowed(true)
	h.send(t, "смотреть", "input")
	if !h.s.DeathTrapStepAllowed() {
		t.Fatal("a command that is not a step must not consume the permission")
	}
	h.send(t, "n", "input")
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("the next step consumes the permission even when it is not into a trap")
	}
	h.anchor(1, 0)
	h.conn.Reset()
	h.send(t, "s", "input")
	if got := h.conn.String(); got != "" {
		t.Fatalf("the spent permission let a step into the trap: %q", got)
	}

	// Armed again: the very next step goes into the trap, once.
	h.s.SetDeathTrapStepAllowed(true)
	h.send(t, "s", "input")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("the armed permission did not let the step through: %q", got)
	}
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("the permission must be spent by the step it allowed")
	}
	states := h.allowStates()
	want := []bool{true, false, true, false}
	if len(states) != len(want) {
		t.Fatalf("map_dt_allow broadcasts = %v, want %v", states, want)
	}
	for i := range want {
		if states[i] != want[i] {
			t.Fatalf("map_dt_allow broadcasts = %v, want %v", states, want)
		}
	}
}

func TestDTPermissionDoesNotOutliveTheConnection(t *testing.T) {
	h := newDTGuardHarness(t)
	h.s.SetDeathTrapStepAllowed(true)
	_ = h.s.Close()
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("an armed permission must be dropped when the MUD connection closes")
	}
}

func TestDTAllowConsoleCommandArmsOnlyForThePlayer(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)

	// An agent may not arm it.
	if err := h.s.SendMCPCommand("#dtallow"); err != nil {
		t.Fatalf("SendMCPCommand: %v", err)
	}
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("#dtallow from MCP must not arm the permission")
	}
	if got := h.conn.String(); got != "" {
		t.Fatalf("#dtallow reached the MUD: %q", got)
	}

	// The player's "#dtallow;s" arms before the step in the same line.
	h.send(t, "#dtallow;s", "input")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("#dtallow;s = %q, want the step sent", got)
	}
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("the step spent the permission")
	}
	// In a list it arms where it stands: the step before it spends nothing,
	// the step after it is the one allowed.
	h.anchor(0, 0)
	h.conn.Reset()
	h.send(t, "s;#dtallow;s", "input")
	if got := h.conn.String(); got != "s\ns\n" {
		t.Fatalf("s;#dtallow;s = %q, want both steps sent", got)
	}

	h.send(t, "#dtallow", "input")
	h.send(t, "#dtallow off", "input")
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("#dtallow off must disarm")
	}
}

// Only an interactive source arms the permission. A trigger may withdraw it but
// not arm it, and neither reaches the MUD.
func TestDTAllowFromATriggerIsRefusedAndNeverReachesTheMUD(t *testing.T) {
	h := newDTGuardHarness(t)
	h.send(t, "#action {^Ловушка раскрыта$} {#dtallow}", "input")
	h.send(t, "#action {^Ловушка закрыта$} {#dtallow off}", "input")
	h.conn.Reset()
	h.s.processLine("Ловушка раскрыта")
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("#dtallow from a trigger must not arm the permission")
	}
	if !h.hasLog(t, "#dtallow is refused here") {
		t.Fatal("the refusal must be told")
	}
	h.s.SetDeathTrapStepAllowed(true)
	h.s.processLine("Ловушка закрыта")
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("#dtallow off from a trigger withdraws the permission")
	}
	if got := h.conn.String(); got != "" {
		t.Fatalf("#dtallow from a trigger reached the MUD: %q", got)
	}
}

// MCP may not arm it in any form: directly, through a #delay, a #ticker, or a
// trigger it made. A hotkey and a clicked button may.
func TestDTAllowOnlyFromInteractiveSources(t *testing.T) {
	h := newDTGuardHarness(t)
	for _, source := range []string{"scheduler", "connect", "trigger", ""} {
		h.s.runDTAllowResult("", source, false)
		if source != "" && h.s.DeathTrapStepAllowed() {
			t.Fatalf("source %q armed the permission", source)
		}
	}
	h.s.SetDeathTrapStepAllowed(false)
	for _, source := range []string{"key", "button"} {
		h.send(t, "#dtallow", source)
		if !h.s.DeathTrapStepAllowed() {
			t.Fatalf("an interactive source %q must arm it", source)
		}
		h.s.SetDeathTrapStepAllowed(false)
	}

	// MCP schedules a #delay: when it is due the dispatcher sends it with the
	// scheduler source, which may not arm.
	h.s.delays = map[string]*delayTask{}
	h.s.vm.SetTimerControl(h.s)
	if err := h.s.SendMCPCommand("#delay {1} {#dtallow}"); err != nil {
		t.Fatal(err)
	}
	var cmd string
	for _, d := range h.s.delays {
		cmd = d.command
	}
	if cmd == "" {
		t.Fatal("precondition: the delay was not scheduled")
	}
	h.send(t, cmd, "scheduler")
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("an MCP-scheduled #delay armed the permission")
	}

	// MCP makes a trigger that arms it.
	h2 := newDTGuardHarness(t)
	if err := h2.s.SendMCPCommand("#action {^Ветер стих$} {#dtallow}"); err != nil {
		t.Fatal(err)
	}
	h2.s.processLine("Ветер стих")
	if h2.s.DeathTrapStepAllowed() {
		t.Fatal("an MCP-made trigger armed the permission")
	}
	if got := h2.conn.String(); got != "" {
		t.Fatalf("reached the MUD: %q", got)
	}
}

func TestDTGuardNoticeFollowsTheAppLanguage(t *testing.T) {
	h := newDTGuardHarness(t)
	if err := h.store.SetSetting("language", "ru"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	h.markDT(t, 0, 0, true) // the cellar north of the grate
	h.send(t, "север", "input")
	notices := h.notices(t)
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "На севере смертельная ловушка — шаг не отправлен.") ||
		!strings.Contains(notices[0], "«Разрешить шаг в ловушку»") {
		t.Fatalf("Russian notice = %q", notices)
	}
}

// Auto (a new database's value) resolves to the system locale detected at
// startup; an explicit en still wins over it.
func TestDTGuardNoticeFollowsTheSystemLanguageOnAuto(t *testing.T) {
	appi18n.SetSystemLocale(appi18n.Russian)
	t.Cleanup(func() { appi18n.SetSystemLocale(appi18n.English) })
	h := newDTGuardHarness(t)
	if err := h.store.SetSetting(appi18n.LanguageSettingKey, appi18n.LanguageAuto); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	h.markDT(t, 0, 0, true)
	h.send(t, "север", "input")
	notices := h.notices(t)
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "На севере смертельная ловушка — шаг не отправлен.") {
		t.Fatalf("auto on a Russian system: notice = %q", notices)
	}

	if err := h.store.SetSetting(appi18n.LanguageSettingKey, "en"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	h.send(t, "север", "input")
	notices = h.notices(t)
	if len(notices) != 2 || strings.HasPrefix(notices[1], "На севере") {
		t.Fatalf("explicit en on a Russian system: notices = %q", notices)
	}
}

// The index a reconnect or a topology write rebuilds from storage keeps an
// empty-coordinate mark (buildActiveIndex reads every dt annotation).
func TestRebuiltIndexKeepsAMarkedEmptyCoordinate(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)
	idx := h.s.buildActiveIndex()
	if !idx.DeathTrapAt(mapper.Coord{Zone: "Z", X: 2, Y: 0, L: 0}) {
		t.Fatal("a rebuilt index lost the empty-coordinate mark")
	}
}

// A map walk to a marked empty coordinate is refused as a death trap before
// planning, and the armed permission does not change that: it is for manual
// steps only.
func TestMapWalkRefusesAMarkedEmptyTargetEvenWithThePermissionArmed(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)
	h.s.SetDeathTrapStepAllowed(true)
	st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 2, Y: 0, L: 0})
	if st.Active || st.Reason != "target is a death trap" {
		t.Fatalf("walk into a marked empty cell = %+v", st)
	}
	if got := h.conn.String(); got != "" {
		t.Fatalf("the walk sent %q", got)
	}
	if !h.s.DeathTrapStepAllowed() {
		t.Fatal("a refused walk must not spend the player's permission")
	}
}

// The walk to a room whose only known way goes through a death trap is refused
// with that reason, and nothing is sent: the niche (1,1) is reached from the
// cellar (0,0) only through the grate (1,0), marked here.
func TestMapWalkSaysWhenTheOnlyWayGoesThroughADeathTrap(t *testing.T) {
	h := newDTGuardHarness(t)
	h.anchor(0, 0)
	h.markDT(t, 1, 0, true)
	st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 1, Y: 1, L: 0})
	if st.Active || st.Reason != "the only known route to the target goes through a death trap" {
		t.Fatalf("walk behind a trap = %+v", st)
	}
	if got := h.conn.String(); got != "" {
		t.Fatalf("the walk sent %q", got)
	}
}

func (h dtGuardHarness) hasLog(t *testing.T, fragment string) bool {
	t.Helper()
	logs, err := h.store.RecentLogs(h.s.sessionID, 50)
	if err != nil {
		t.Fatalf("RecentLogs: %v", err)
	}
	for _, entry := range logs {
		if strings.Contains(entry.PlainText, fragment) {
			return true
		}
	}
	return false
}

// A queued step the MUD refused with a reply the format does not list stays in
// the queue; the next step is judged from every cell the player can be in.
// At the grate (1,0) with the cell west of it (1,-1) marked: "n" goes and is
// refused by the MUD unseen, then "w" really leads into the trap.
func TestDTGuardJudgesAStepAfterAnUnansweredOne(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 1, -1, true)
	h.send(t, "n", "input")
	h.conn.Reset()
	h.send(t, "w", "input")
	if got := h.conn.String(); got != "" {
		t.Fatalf("after an unanswered n, w into the trap was sent: %q", got)
	}
}

// A queued step is judged from every combination of the queue: a refused s
// does not cancel the e after it. "s;e;n" from the cellar with a trap at
// (-1,1) — where n leads if s failed and e succeeded — holds n until both are
// confirmed, then sends it; nothing is refused.
func TestDTGuardHoldsAStepDeadlyIfAnEarlierOneFailedAndALaterOneSucceeded(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, -1, 1, true)
	h.anchor(0, 0)
	h.conn.Reset()
	h.send(t, "s;e;n", "input")
	if got := h.conn.String(); got != "s\ne\n" {
		t.Fatalf("sent %q, want n held; notices %q", got, h.notices(t))
	}
	h.mudAnswers(grateBlock, nicheBlock)
	if got := h.conn.String(); got != "s\ne\nn\n" {
		t.Fatalf("sent %q, want n after s and e were confirmed; notices %q", got, h.notices(t))
	}
	if n := h.notices(t); len(n) != 0 {
		t.Fatalf("nothing is refused: %q", n)
	}
}

// Two steps sent at once (input and a hotkey) are judged one after the other:
// the trap two cells south of the cellar is never reached by both going.
func TestDTGuardSerializesConcurrentSteps(t *testing.T) {
	for i := 0; i < 60; i++ {
		h := newDTGuardHarness(t)
		h.markDT(t, 2, 0, true)
		h.anchor(0, 0)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, src := range []string{"input", "key"} {
			wg.Add(1)
			go func(src string) {
				defer wg.Done()
				<-start
				_ = h.s.SendCommand("s", src)
			}(src)
		}
		close(start)
		wg.Wait()
		if got := strings.Count(h.conn.String(), "s\n"); got > 1 {
			t.Fatalf("run %d: both concurrent steps reached the MUD", i)
		}
	}
}

type failingConn struct{ recordingConn }

func (c *failingConn) Write(_ []byte) (int, error) { return 0, io.ErrClosedPipe }

// The permission is spent by a step that is actually written: not by one the
// hop barrier turned away, nor by one whose write failed.
func TestDTPermissionIsSpentOnlyByAWrittenStep(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)
	h.s.SetDeathTrapStepAllowed(true)
	h.s.mapWalkMu.Lock()
	h.s.manualMoveReserved = true
	h.s.mapWalkMu.Unlock()
	_ = h.s.SendCommand("s", "input")
	if !h.s.DeathTrapStepAllowed() {
		t.Fatal("a step the hop barrier refused spent the permission")
	}
	h.s.mapWalkMu.Lock()
	h.s.manualMoveReserved = false
	h.s.mapWalkMu.Unlock()
	h.s.conn = &failingConn{}
	_ = h.s.SendCommand("s", "input")
	if !h.s.DeathTrapStepAllowed() {
		t.Fatal("a step whose write failed spent the permission")
	}
}

// Every change carries a newer sequence number, so a tab can drop a stale one;
// the restore snapshot carries the current one and the time left.
func TestDTPermissionChangesAreOrderedAndExpire(t *testing.T) {
	h := newDTGuardHarness(t)
	h.s.dtAllowTimeout = 400 * time.Millisecond
	h.s.SetDeathTrapStepAllowed(true)
	snap := h.s.DeathTrapStepMsg()
	if snap.MapDTAllow == nil || !*snap.MapDTAllow || snap.MapDTAllowLeftMS <= 0 || snap.MapDTAllowLeftMS > 400 || snap.MapDTAllowSeq == 0 {
		t.Fatalf("armed snapshot = %+v", snap)
	}
	// A per-session counter from 1 and an epoch per session object, both well
	// inside a JS safe integer (2^53).
	const jsSafe = 1 << 53
	if snap.MapDTAllowSeq != 1 || snap.MapDTAllowEpoch == 0 || snap.MapDTAllowEpoch >= jsSafe {
		t.Fatalf("seq/epoch = %d/%d, want 1 and a safe epoch", snap.MapDTAllowSeq, snap.MapDTAllowEpoch)
	}
	if other := newDTGuardHarness(t).s.DeathTrapStepMsg(); other.MapDTAllowEpoch <= snap.MapDTAllowEpoch {
		t.Fatalf("a later session must have a later epoch: %d after %d", other.MapDTAllowEpoch, snap.MapDTAllowEpoch)
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.s.DeathTrapStepAllowed() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("the permission did not expire")
	}
	for !h.hasLog(t, "The permission to step into a death trap expired.") {
		if time.Now().After(deadline) {
			t.Fatal("the expiry must be told")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.mu.Lock()
	var seqs []uint64
	for _, m := range *h.msgs {
		if m.Type == "map_dt_allow" {
			seqs = append(seqs, m.MapDTAllowSeq)
		}
	}
	h.mu.Unlock()
	if len(seqs) != 2 || seqs[1] <= seqs[0] {
		t.Fatalf("map_dt_allow sequence = %v, want two increasing", seqs)
	}
}

// Starting a map walk ends the permission: it is for a manual step only.
func TestDTPermissionEndsWhenAMapWalkStarts(t *testing.T) {
	h := newDTGuardHarness(t)
	h.s.SetDeathTrapStepAllowed(true)
	st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 1, Y: 1, L: 0})
	if st.Reason != "" && !st.Active && st.State != "completed" {
		t.Fatalf("precondition: the walk must start, got %+v", st)
	}
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("a started walk must end the permission")
	}
}

// A command that is not a direction word but takes a recorded passage — here a
// traversal phrase on the grate's east face into the niche — is guarded too.
func TestDTGuardRefusesAPassageCommandIntoATrap(t *testing.T) {
	h := newDTGuardHarness(t)
	phrase := "протиснуться в нишу"
	_, found, err := h.store.ApplyTopologyOp(h.setID, storage.TopologyOp{
		Kind: storage.TopoSetEdgeAttrs, Zone: "Z", X: 1, Y: 0, L: 0, Dir: "E",
		Attrs: storage.EdgeAttrPatch{Phrase: &phrase},
	})
	if err != nil || !found {
		t.Fatalf("set phrase: found=%v err=%v", found, err)
	}
	h.s.reloadPreservingPosition()
	h.markDT(t, 1, 1, true)
	h.send(t, phrase+";смотреть", "input")
	if got := h.conn.String(); got != "смотреть\n" {
		t.Fatalf("the passage into the trap was sent: %q", got)
	}
	if !h.hasLog(t, "Death trap behind \"протиснуться в нишу\" — command not sent.") {
		t.Fatal("the passage refusal must be told")
	}
	h.conn.Reset()
	h.s.SetDeathTrapStepAllowed(true)
	h.send(t, phrase, "input")
	if got := h.conn.String(); got != phrase+"\n" || h.s.DeathTrapStepAllowed() {
		t.Fatalf("allowed passage = %q armed=%v, want sent and spent", got, h.s.DeathTrapStepAllowed())
	}
}

// After a refused step a trigger action's other movement commands are dropped
// too; its other commands still go.
func TestDTGuardDropsTheRestOfATriggerAction(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)
	h.send(t, "#action {^Пол дрожит$} {s;смотреть;e}", "input")
	h.conn.Reset()
	h.s.processLine("Пол дрожит")
	if got := h.conn.String(); got != "смотреть\n" {
		t.Fatalf("trigger after a refused step sent %q", got)
	}
}

// A mark applied while the index was being rebuilt from storage survives the
// swap, even though the rebuild read storage before the mark was written.
func TestDTMarkDuringARebuildSurvivesTheSwap(t *testing.T) {
	h := newDTGuardHarness(t)
	once := false
	h.s.testAfterIndexBuild = func() {
		if once {
			return
		}
		once = true
		h.markDT(t, 2, 0, true)
	}
	h.s.reloadPreservingPosition()
	var marked bool
	h.s.WithMapTracker(func(tr *mapper.Tracker) {
		marked = tr.Index().DeathTrapAt(mapper.Coord{Zone: "Z", X: 2, Y: 0, L: 0})
	})
	if !marked {
		t.Fatal("the mark written during the rebuild was lost with the swap")
	}
}

// MCP is told what the guard refused instead of "sent".
func TestMCPSendReportCountsRefusedSteps(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markDT(t, 2, 0, true)
	report, err := h.s.SendMCPCommandReport("s;n")
	if err != nil {
		t.Fatal(err)
	}
	if report.Refused != 2 || len(report.Sent) != 0 {
		t.Fatalf("report = %+v, want the refused step and the dropped one", report)
	}
}

// The passage check and the permission it relies on share the hop slot with
// direction steps: with the permission armed and a passage into the trap
// admitted, a step sent before the passage is written cannot get in between and
// spend the permission — one permission, one movement into danger.
func TestDTPassageAndStepShareThePermissionAtomically(t *testing.T) {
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
	h.s.SetDeathTrapStepAllowed(true)
	h.s.testBeforePassageWrite = func() {
		h.s.testBeforePassageWrite = nil
		_ = h.s.SendCommand("n", "input")
	}
	h.send(t, phrase, "input")
	got := h.conn.String()
	if strings.Contains(got, phrase) && strings.Contains(got, "n\n") {
		t.Fatalf("one permission let both the passage into the trap and a step through: %q", got)
	}
	if got != phrase+"\n" {
		t.Fatalf("sent %q, want only the admitted passage", got)
	}
}

// Only a known passage command is looked at under the map lock.
func TestDTPassagePreFilterKnowsOnlyTheIndexCommands(t *testing.T) {
	h := newDTGuardHarness(t)
	phrase := "протиснуться в нишу"
	if _, found, err := h.store.ApplyTopologyOp(h.setID, storage.TopologyOp{
		Kind: storage.TopoSetEdgeAttrs, Zone: "Z", X: 1, Y: 0, L: 0, Dir: "E",
		Attrs: storage.EdgeAttrPatch{Phrase: &phrase},
	}); err != nil || !found {
		t.Fatalf("set phrase: found=%v err=%v", found, err)
	}
	h.s.reloadPreservingPosition()
	if !h.s.mayBePassage("  Протиснуться в нишу ") || h.s.mayBePassage("смотреть") {
		t.Fatal("the pre-filter must know the phrase and nothing else")
	}
}

// A logged mark of another map set (or of a zone the new index no longer has)
// is not replayed onto the index being installed.
func TestDTMarkReplayKeepsToItsSetAndZone(t *testing.T) {
	h := newDTGuardHarness(t)
	h.s.testAfterIndexBuild = func() {
		h.s.testAfterIndexBuild = nil
		h.s.mapMu.Lock()
		h.s.logDTMarkLocked(h.setID+100, mapper.Coord{Zone: "Z", X: 2, Y: 0, L: 0}, true, nil)
		h.s.logDTMarkLocked(h.setID, mapper.Coord{Zone: "Пропавшая", X: 0, Y: 0, L: 0}, true, nil)
		h.s.mapMu.Unlock()
	}
	h.s.reloadPreservingPosition()
	h.s.WithMapTracker(func(tr *mapper.Tracker) {
		idx := tr.Index()
		if idx.DeathTrapAt(mapper.Coord{Zone: "Z", X: 2, Y: 0, L: 0}) {
			t.Fatal("a mark of another map set was replayed")
		}
		if idx.DeathTrapAt(mapper.Coord{Zone: "Пропавшая", X: 0, Y: 0, L: 0}) {
			t.Fatal("a mark of a zone the index does not have was replayed")
		}
	})
}

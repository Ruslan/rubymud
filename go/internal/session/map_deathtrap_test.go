package session

import (
	"strings"
	"sync"
	"testing"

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
	store := newProfileTestStore(t)
	rec, err := store.CreateSession("t", "127.0.0.1", 4000)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := store.EnsureSessionProfiles(rec.ID, "t"); err != nil {
		t.Fatalf("EnsureSessionProfiles: %v", err)
	}
	setID, err := store.CreateMapSet(storage.MapSetInput{
		Name: "dt-guard", RoomCount: 3, ZoneCount: 1,
		Rooms: []storage.Room{
			{Zone: "Z", X: 0, Y: 0, L: 0, Tag: intPtr(1), Hint: "Сырой погреб", Desc: "a", Exits: "S", EDirs: `["S"]`, Doors: "[]"},
			{Zone: "Z", X: 1, Y: 0, L: 0, Tag: intPtr(2), Hint: "Ржавая решётка", Desc: "b", Exits: "N S E", EDirs: `["N","S","E"]`, Doors: "[]"},
			{Zone: "Z", X: 1, Y: 1, L: 0, Tag: intPtr(3), Hint: "Тёплая ниша", Desc: "c", Exits: "W", EDirs: `["W"]`, Doors: "[]"},
		},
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
// grate) goes and the second (into the trap beyond) does not, while the rest of
// the line still runs.
func TestDTGuardChecksEachExpandedStepAsTheTrackerPredictsIt(t *testing.T) {
	for _, line := range []string{"2s", "#2 s", "s;s;n"} {
		t.Run(line, func(t *testing.T) {
			h := newDTGuardHarness(t)
			h.markDT(t, 2, 0, true)
			h.anchor(0, 0)
			h.send(t, line, "input")
			want := "s\n"
			if line == "s;s;n" {
				want = "s\nn\n"
			}
			if got := h.conn.String(); got != want {
				t.Fatalf("%q sent %q, want %q", line, got, want)
			}
			if got := len(h.notices(t)); got != 1 {
				t.Fatalf("want exactly one refused step, got %d notices", got)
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

func TestDTAllowFromATriggerArmsAndNeverReachesTheMUD(t *testing.T) {
	h := newDTGuardHarness(t)
	h.send(t, "#action {^Ловушка раскрыта$} {#dtallow}", "input")
	h.conn.Reset()
	h.s.processLine("Ловушка раскрыта")
	if !h.s.DeathTrapStepAllowed() {
		t.Fatal("#dtallow from the player's trigger must arm the permission")
	}
	if got := h.conn.String(); got != "" {
		t.Fatalf("#dtallow from a trigger reached the MUD: %q", got)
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

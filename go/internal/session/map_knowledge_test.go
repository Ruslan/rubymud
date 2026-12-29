package session

import (
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// Invented corridor along S (S = x+1) of zone "Z":
//
//	(0,0) «Причал»  (1,0) «Тропа»  (2,0) «Мост»  (3,0) «Гостиница»  (4,0) «Сад»
func knowledgeCorridorRooms() []storage.Room {
	return []storage.Room{
		{Zone: "Z", X: 0, Y: 0, L: 0, Tag: intPtr(1), Hint: "Причал", Desc: "a", Exits: "S", EDirs: `["S"]`, Doors: "[]"},
		{Zone: "Z", X: 1, Y: 0, L: 0, Tag: intPtr(2), Hint: "Тропа", Desc: "b", Exits: "N S", EDirs: `["N","S"]`, Doors: "[]"},
		{Zone: "Z", X: 2, Y: 0, L: 0, Tag: intPtr(3), Hint: "Мост", Desc: "c", Exits: "N S", EDirs: `["N","S"]`, Doors: "[]"},
		{Zone: "Z", X: 3, Y: 0, L: 0, Tag: intPtr(4), Hint: "Гостиница", Desc: "d", Exits: "N S", EDirs: `["N","S"]`, Doors: "[]"},
		{Zone: "Z", X: 4, Y: 0, L: 0, Tag: intPtr(5), Hint: "Сад", Desc: "e", Exits: "N", EDirs: `["N"]`, Doors: "[]"},
	}
}

// annotate writes knowledge and applies it to the live index, as the manager
// does for every annotation write.
func (h dtGuardHarness) annotate(t *testing.T, x, y int, f storage.AnnotationFields) {
	t.Helper()
	a, err := h.store.UpsertRoomAnnotation(h.setID, "Z", x, y, 0, f)
	if err != nil {
		t.Fatalf("UpsertRoomAnnotation: %v", err)
	}
	h.s.ApplyKnowledge("Z", x, y, 0, mapper.CellKnowledge{Hazard: a.Hazard, Strategy: a.Strategy})
}

func (h dtGuardHarness) logLines(t *testing.T, substr string) []string {
	t.Helper()
	logs, err := h.store.RecentLogs(h.s.sessionID, 100)
	if err != nil {
		t.Fatalf("RecentLogs: %v", err)
	}
	var out []string
	for _, e := range logs {
		if strings.Contains(e.PlainText, substr) {
			out = append(out, e.PlainText)
		}
	}
	return out
}

func kStr(s string) *string { return &s }

func zc(x int) mapper.Coord { return mapper.Coord{Zone: "Z", X: x, Y: 0, L: 0} }

// stop_before_hazard pauses on the cell before the first hazard cell and says
// what is ahead; resume walks THROUGH that cell, and a later, different
// hazard cell stops the walk again. A strategy alone does not stop it.
func TestMapWalkStopsBeforeHazardAndResumesThrough(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	if err := h.store.SetSetting("language", "en"); err != nil {
		t.Fatal(err)
	}
	h.annotate(t, 1, 0, storage.AnnotationFields{Strategy: kStr("strategy only: never stops")})
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("тролль под мостом"), Strategy: kStr("заплатить монету")})
	h.annotate(t, 3, 0, storage.AnnotationFields{Hazard: kStr("злая собака")})
	h.anchor(0, 0)

	st := h.s.StartMapWalkWith(zc(4), MapWalkOptions{StopBeforeHazard: true})
	if !st.Active || st.State != "running" || !st.StopBeforeHazard || h.conn.String() != "s\n" {
		t.Fatalf("start = %+v writes %q", st, h.conn.String())
	}
	// Into the strategy-only cell: no stop. The next hop enters the troll's
	// bridge: the walk pauses on the path, nothing is written.
	confirmWalkAt(h.s, zc(1))
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("writes after the first hop = %q, want no hop into the hazard", got)
	}
	st, active := h.s.MapWalkSnapshot()
	if !active || st.State != "paused" || st.Ahead == nil || st.Ahead.X != 2 || st.Ahead.Hazard != "тролль под мостом" ||
		st.Ahead.Strategy != "заплатить монету" || st.Ahead.Hint != "Мост" || st.Ahead.Step != 2 {
		t.Fatalf("paused state = %+v ahead %+v", st, st.Ahead)
	}
	if place, ok := MapWalkHazardFromReason(st.Reason); !ok || !strings.Contains(place, "Мост") {
		t.Fatalf("pause reason = %q", st.Reason)
	}
	if notes := h.logLines(t, "Route paused before a hazard"); len(notes) != 1 || !strings.Contains(notes[0], "тролль под мостом") || !strings.Contains(notes[0], "заплатить монету") {
		t.Fatalf("notice = %q", notes)
	}

	// Resume walks through the bridge...
	st = h.s.ResumeMapWalk()
	if !st.Active || st.State != "running" || st.Ahead != nil || h.conn.String() != "s\ns\n" {
		t.Fatalf("resume = %+v writes %q", st, h.conn.String())
	}
	// ...and stops again before the next, different hazard.
	confirmWalkAt(h.s, zc(2))
	st, _ = h.s.MapWalkSnapshot()
	if st.State != "paused" || st.Ahead == nil || st.Ahead.X != 3 || st.Ahead.Hazard != "злая собака" || h.conn.String() != "s\ns\n" {
		t.Fatalf("second pause = %+v ahead %+v writes %q", st, st.Ahead, h.conn.String())
	}
	st = h.s.ResumeMapWalk()
	if st.State != "running" || h.conn.String() != "s\ns\ns\n" {
		t.Fatalf("second resume = %+v writes %q", st, h.conn.String())
	}
	confirmWalkAt(h.s, zc(3))
	if got := h.conn.String(); got != "s\ns\ns\ns\n" {
		t.Fatalf("writes = %q, want the last hop", got)
	}
	confirmWalkAt(h.s, zc(4))
	if _, active := h.s.MapWalkSnapshot(); active {
		t.Fatal("the walk did not complete")
	}
}

// Without the option the walk goes through hazards (the route never avoids
// them), and the warnings of its untravelled route are reported.
func TestMapWalkWithoutStopGoesThroughHazardsAndReportsWarnings(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("тролль")})
	h.annotate(t, 4, 0, storage.AnnotationFields{Strategy: kStr("сорвать яблоко")})
	h.anchor(1, 0)
	st := h.s.StartMapWalk(zc(4))
	if !st.Active || st.State != "running" || h.conn.String() != "s\n" {
		t.Fatalf("start = %+v writes %q", st, h.conn.String())
	}
	w, ready := h.s.MapWalkRouteWarnings(st.Request)
	if ready != MapWalkWarningsReady || len(w) != 2 || w[0].Step != 1 || w[0].Hazard != "тролль" || w[1].Step != 3 || w[1].Strategy != "сорвать яблоко" || w[1].Hint != "Сад" {
		t.Fatalf("warnings = %+v", w)
	}
	confirmWalkAt(h.s, zc(2))
	if got := h.conn.String(); got != "s\ns\n" {
		t.Fatalf("writes = %q", got)
	}
}

// Knowledge survives an index rebuild (it is read from storage), and a change
// made while a rebuild reads storage is replayed onto the new index.
func TestRebuiltIndexKeepsKnowledge(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("тролль")})
	h.s.testAfterIndexBuild = func() {
		h.s.testAfterIndexBuild = nil
		h.annotate(t, 3, 0, storage.AnnotationFields{Strategy: kStr("written during the rebuild")})
	}
	h.s.reloadPreservingPosition()
	h.s.mapMu.Lock()
	idx := h.s.mapTracker.Index()
	k2, ok2 := idx.KnowledgeAt(zc(2))
	k3, ok3 := idx.KnowledgeAt(zc(3))
	h.s.mapMu.Unlock()
	if !ok2 || k2.Hazard != "тролль" || !ok3 || k3.Strategy != "written during the rebuild" {
		t.Fatalf("after rebuild: %+v %v / %+v %v", k2, ok2, k3, ok3)
	}
}

// #goto searches bookmark names of the active set: none, several (listed),
// an exact name among several, a bookmark on a cell with no room, and a
// death-trap target (refused like any walk).
func TestGotoConsoleCommand(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	if err := h.store.SetSetting("language", "en"); err != nil {
		t.Fatal(err)
	}
	for _, b := range []struct {
		x, y  int
		label string
	}{
		{3, 0, "Гостиница"},
		{4, 0, "Гостиница в саду"},
		{9, 9, "Пустырь"}, // no room there
		{1, 0, "Капкан"},
	} {
		if _, err := h.store.UpsertRoomAnnotation(h.setID, "Z", b.x, b.y, 0, storage.AnnotationFields{FavoriteLabel: kStr(b.label)}); err != nil {
			t.Fatal(err)
		}
	}
	h.markDT(t, 1, 0, true)
	h.anchor(2, 0)

	h.send(t, "#goto замок", "input")
	if got := h.logLines(t, "#goto: no bookmark matches \"замок\""); len(got) != 1 {
		t.Fatalf("none: %q", h.logLines(t, "#goto"))
	}
	h.send(t, "#goto {гостин}", "input")
	if got := h.logLines(t, "2 bookmarks match \"гостин\""); len(got) != 1 {
		t.Fatalf("many: %q", h.logLines(t, "#goto"))
	}
	if got := h.logLines(t, "Гостиница в саду — Z 4,0,0"); len(got) != 1 {
		t.Fatalf("many list: %q", h.logLines(t, "Гостиница"))
	}
	if h.conn.String() != "" {
		t.Fatalf("a refused #goto wrote %q", h.conn.String())
	}
	h.send(t, "#goto пустырь", "input")
	if got := h.logLines(t, "cannot walk to \"Пустырь\" (Z 9,9,0): no room is recorded"); len(got) != 1 {
		t.Fatalf("no room: %q", h.logLines(t, "#goto"))
	}
	h.send(t, "#goto капкан", "input")
	if got := h.logLines(t, "cannot walk to \"Капкан\" (Z 1,0,0): target is a death trap"); len(got) != 1 {
		t.Fatalf("death trap: %q", h.logLines(t, "#goto"))
	}
	if h.conn.String() != "" {
		t.Fatalf("a refused #goto wrote %q", h.conn.String())
	}
	// The exact name wins among several; the walk starts like «Идти».
	h.send(t, "#goto ГОСТИНИЦА", "input")
	if got := h.logLines(t, "#goto: walking to \"Гостиница\" (Z 3,0,0)."); len(got) != 1 {
		t.Fatalf("one: %q", h.logLines(t, "#goto"))
	}
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("walk writes = %q", got)
	}
	st, active := h.s.MapWalkSnapshot()
	if !active || st.Total != 1 {
		t.Fatalf("walk = %+v", st)
	}
}

// #goto speaks the app language.
func TestGotoConsoleCommandRussian(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	if err := h.store.SetSetting("language", "ru"); err != nil {
		t.Fatal(err)
	}
	h.send(t, "#goto Ёлка", "input")
	if got := h.logLines(t, "#goto: нет закладки, подходящей под «Ёлка»."); len(got) != 1 {
		t.Fatalf("ru none: %q", h.logLines(t, "#goto"))
	}
	h.send(t, "#goto", "input")
	if got := h.logLines(t, "#goto: использование:"); len(got) != 1 {
		t.Fatalf("ru usage: %q", h.logLines(t, "#goto"))
	}
}

// gotoOrderHarness: the corridor anchored on the bridge, a bookmark one step
// south.
func gotoOrderHarness(t *testing.T) dtGuardHarness {
	t.Helper()
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	if err := h.store.SetSetting("language", "en"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.UpsertRoomAnnotation(h.setID, "Z", 3, 0, 0, storage.AnnotationFields{FavoriteLabel: kStr("Гостиница")}); err != nil {
		t.Fatal(err)
	}
	h.anchor(2, 0)
	return h
}

// #goto keeps its place in the line: the commands before it are written
// first, the walk starts at its turn, and the ones after follow — from the
// input line, an alias and a trigger alike.
func TestGotoKeepsItsPlaceInTheLine(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		h := gotoOrderHarness(t)
		h.send(t, "stand;#goto Гостиница", "input")
		if got := h.conn.String(); got != "stand\ns\n" {
			t.Fatalf("writes = %q, want stand before the walk's hop", got)
		}
	})
	t.Run("after", func(t *testing.T) {
		h := gotoOrderHarness(t)
		h.send(t, "#goto Гостиница;look", "input")
		if got := h.conn.String(); got != "s\nlook\n" {
			t.Fatalf("writes = %q, want the hop before look", got)
		}
	})
	t.Run("step before", func(t *testing.T) {
		// The line's own step goes first; the walk then sees the step pending
		// and says so instead of claiming to walk and being stopped by it.
		h := gotoOrderHarness(t)
		h.send(t, "n;#goto Гостиница", "input")
		if got := h.conn.String(); got != "n\n" {
			t.Fatalf("writes = %q, want only the line's step", got)
		}
		if _, active := h.s.MapWalkSnapshot(); active {
			t.Fatal("a walk started behind an unconfirmed step")
		}
		if got := h.logLines(t, "#goto: walking to"); len(got) != 0 {
			t.Fatalf("claimed to walk: %q", got)
		}
		if got := h.logLines(t, "#goto: cannot walk to \"Гостиница\""); len(got) != 1 {
			t.Fatalf("refusal: %q", h.logLines(t, "#goto"))
		}
	})
	t.Run("alias", func(t *testing.T) {
		h := gotoOrderHarness(t)
		h.send(t, "#alias {ночлег} {stand;#goto Гостиница}", "input")
		h.conn.Reset()
		h.send(t, "ночлег", "input")
		if got := h.conn.String(); got != "stand\ns\n" {
			t.Fatalf("alias writes = %q", got)
		}
	})
	t.Run("trigger", func(t *testing.T) {
		h := gotoOrderHarness(t)
		h.send(t, "#action {^Петух поёт$} {stand;#goto Гостиница;look}", "input")
		h.conn.Reset()
		h.s.processLine("Петух поёт")
		// stand goes before the walk. A walk started while a MUD line is read
		// sends its first hop at the end of that line (line_gate.go: the
		// line's triggers are in before a hop is judged), so the trigger's
		// own look is written before that hop.
		if got := h.conn.String(); got != "stand\nlook\ns\n" {
			t.Fatalf("trigger writes = %q", got)
		}
		if _, active := h.s.MapWalkSnapshot(); !active {
			t.Fatal("the trigger's #goto started no walk")
		}
	})
}

// Several bookmarks named exactly as the query: only those are listed, not
// the partial matches.
func TestGotoListsOnlyExactMatchesWhenSeveral(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	if err := h.store.SetSetting("language", "en"); err != nil {
		t.Fatal(err)
	}
	for _, b := range []struct {
		x     int
		label string
	}{{3, "Гостиница"}, {4, "гостиница"}, {1, "Гостиница у моста"}} {
		if _, err := h.store.UpsertRoomAnnotation(h.setID, "Z", b.x, 0, 0, storage.AnnotationFields{FavoriteLabel: kStr(b.label)}); err != nil {
			t.Fatal(err)
		}
	}
	h.send(t, "#goto Гостиница", "input")
	if got := h.logLines(t, "2 bookmarks match"); len(got) != 1 {
		t.Fatalf("exact list: %q", h.logLines(t, "#goto"))
	}
	if got := h.logLines(t, "Гостиница у моста —"); len(got) != 0 {
		t.Fatalf("a partial match was listed: %q", got)
	}
	if h.conn.String() != "" {
		t.Fatalf("an ambiguous #goto walked: %q", h.conn.String())
	}
}

// While a walk is paused before a hazard, a change of that cell's knowledge
// updates what the pause says; clearing the hazard drops it, and the walk
// stays paused for the player to continue.
func TestPausedHazardFollowsKnowledgeChanges(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("тролль")})
	h.anchor(1, 0)
	h.s.StartMapWalkWith(zc(4), MapWalkOptions{StopBeforeHazard: true})
	st, _ := h.s.MapWalkSnapshot()
	if st.State != "paused" || st.Ahead == nil || st.Ahead.Hazard != "тролль" {
		t.Fatalf("pause = %+v", st)
	}
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("два тролля"), Strategy: kStr("ждать ночи")})
	st, _ = h.s.MapWalkSnapshot()
	if st.Ahead == nil || st.Ahead.Hazard != "два тролля" || st.Ahead.Strategy != "ждать ночи" {
		t.Fatalf("after the edit = %+v ahead %+v", st, st.Ahead)
	}
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("")})
	st, active := h.s.MapWalkSnapshot()
	if !active || st.State != "paused" || st.Ahead != nil || st.Reason != mapWalkHazardClearedReason || !st.CanResume {
		t.Fatalf("after clearing = %+v", st)
	}
	if key, _, _ := MapWalkReasonKey(st.Reason); key == "" || strings.Contains(string(key), "failed") {
		t.Fatalf("cleared reason key = %q", key)
	}
	st = h.s.ResumeMapWalk()
	if st.State != "running" || h.conn.String() != "s\n" {
		t.Fatalf("resume = %+v writes %q", st, h.conn.String())
	}
}

// A walk paused before a hazard and then paused again for another reason (a
// manual move whose outcome is unknown) keeps that reason: a later edit of the
// hazard cell's knowledge must not write the hazard reason back over it.
func TestHazardEditKeepsAnotherPauseReason(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("тролль")})
	h.anchor(1, 0)
	h.s.StartMapWalkWith(zc(4), MapWalkOptions{StopBeforeHazard: true})
	if st, _ := h.s.MapWalkSnapshot(); st.State != "paused" || st.Ahead == nil {
		t.Fatalf("pause = %+v", st)
	}
	const manual = "manual movement command outcome unknown — re-anchor before continuing"
	h.s.conn = &partialWriteConn{n: 1}
	if err := h.s.commitManualMapMove("south", "S", "input"); err == nil {
		t.Fatal("short manual write accepted")
	}
	st, active := h.s.MapWalkSnapshot()
	if !active || st.State != "paused" || st.Reason != manual || st.Ahead != nil {
		t.Fatalf("after the unknown manual move = %+v ahead %+v", st, st.Ahead)
	}
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("два тролля")})
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("")})
	st, _ = h.s.MapWalkSnapshot()
	if st.Reason != manual || st.Ahead != nil {
		t.Fatalf("a knowledge edit rewrote the pause: %+v ahead %+v", st, st.Ahead)
	}
}

// A hazard cleared during the pause and written again to the same cell during
// that pause is shown again (the pause is before it once more), and Continue
// walks through what the pause shows. While cleared, the cell is not among
// the cells the walk passes with the player's consent.
func TestClearedHazardWrittenAgainDuringPauseIsShownAgain(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("тролль")})
	h.anchor(1, 0)
	h.s.StartMapWalkWith(zc(4), MapWalkOptions{StopBeforeHazard: true})
	passed := func() bool {
		h.s.mapWalkMu.Lock()
		defer h.s.mapWalkMu.Unlock()
		return h.s.mapWalk != nil && h.s.mapWalk.passedHazards[zc(2)]
	}
	if !passed() {
		t.Fatal("the paused-before cell is not passed")
	}
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("")})
	st, _ := h.s.MapWalkSnapshot()
	if st.Ahead != nil || st.Reason != mapWalkHazardClearedReason || passed() {
		t.Fatalf("after clearing = %+v passed=%v", st, passed())
	}
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("тролль вернулся"), Strategy: kStr("ждать ночи")})
	st, active := h.s.MapWalkSnapshot()
	if !active || st.State != "paused" || st.Ahead == nil || st.Ahead.X != 2 || st.Ahead.Hazard != "тролль вернулся" ||
		st.Ahead.Strategy != "ждать ночи" || st.Ahead.Hint != "Мост" || st.Ahead.Step != 1 {
		t.Fatalf("after writing it again = %+v ahead %+v", st, st.Ahead)
	}
	if place, ok := MapWalkHazardFromReason(st.Reason); !ok || !strings.Contains(place, "Мост") || !passed() {
		t.Fatalf("reason = %q passed=%v", st.Reason, passed())
	}
	st = h.s.ResumeMapWalk()
	if st.State != "running" || h.conn.String() != "s\n" {
		t.Fatalf("resume = %+v writes %q", st, h.conn.String())
	}
}

// A walk replaced while its hop is in flight waits behind that hop. Asked
// about the waiting replacement (or about whatever is live), the warnings are
// pending; asked about the replaced request — or an older one — the caller is
// told its route was replaced, not that warnings are coming.
func TestMapWalkRouteWarningsTellASupersededCallerItsRouteWasReplaced(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, knowledgeCorridorRooms())
	h.annotate(t, 2, 0, storage.AnnotationFields{Hazard: kStr("тролль")})
	h.anchor(0, 0)
	first := h.s.StartMapWalkWith(zc(4), MapWalkOptions{})
	if !first.Active || h.conn.String() != "s\n" {
		t.Fatalf("first = %+v writes %q", first, h.conn.String())
	}
	if w, state := h.s.MapWalkRouteWarnings(first.Request); state != MapWalkWarningsReady || len(w) != 1 {
		t.Fatalf("first route warnings = %v %v", w, state)
	}
	second := h.s.StartMapWalkWith(zc(3), MapWalkOptions{})
	third := h.s.StartMapWalkWith(zc(2), MapWalkOptions{})
	if third.Request == second.Request || second.Request == first.Request {
		t.Fatalf("requests %d %d %d", first.Request, second.Request, third.Request)
	}
	for _, c := range []struct {
		request uint64
		want    MapWalkWarningsState
	}{
		{third.Request, MapWalkWarningsPending},
		{0, MapWalkWarningsPending},
		{second.Request, MapWalkWarningsReplaced},
		{first.Request, MapWalkWarningsReplaced},
	} {
		if _, state := h.s.MapWalkRouteWarnings(c.request); state != c.want {
			t.Fatalf("request %d: state %v, want %v", c.request, state, c.want)
		}
	}
	// Once the old hop lands, the replacement is the live route; the replaced
	// requests stay replaced.
	confirmWalkAt(h.s, zc(1))
	if _, state := h.s.MapWalkRouteWarnings(third.Request); state != MapWalkWarningsReady {
		t.Fatalf("live replacement state = %v", state)
	}
	if _, state := h.s.MapWalkRouteWarnings(first.Request); state != MapWalkWarningsReplaced {
		t.Fatalf("first after the hop = %v", state)
	}
}

// #goto is a movement item of its line: after a refused step it is dropped
// with the line's other steps — no walk from where the player did not go.
func TestGotoAfterARefusedStepIsDropped(t *testing.T) {
	h := gotoOrderHarness(t)
	h.markDT(t, 1, 0, true)
	h.send(t, "n;#goto Гостиница;look", "input")
	if got := h.conn.String(); got != "look\n" {
		t.Fatalf("writes = %q, want only the line's non-movement command", got)
	}
	if _, active := h.s.MapWalkSnapshot(); active {
		t.Fatal("#goto walked after the line's refused step")
	}
	if got := h.logLines(t, "#goto:"); len(got) != 0 {
		t.Fatalf("#goto ran: %q", got)
	}
}

// A #goto's own output goes to its result's buffer, main when it names none.
func TestGotoOutputGoesToItsResultsBuffer(t *testing.T) {
	h := gotoOrderHarness(t)
	for _, c := range []struct{ echo, want string }{{"chat", "chat"}, {"", "main"}} {
		if err := h.s.dispatchOutgoing(newTriggerBatch(), outgoing{text: "замок", gotoQuery: true, echoBuffer: c.echo}, false); err != nil {
			t.Fatal(err)
		}
		logs, err := h.store.RecentLogs(h.s.sessionID, 100)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range logs {
			if strings.Contains(e.PlainText, `no bookmark matches "замок"`) && e.Buffer == c.want {
				found = true
			}
		}
		if !found {
			t.Fatalf("echo buffer %q: no #goto line in %q", c.echo, c.want)
		}
	}
}

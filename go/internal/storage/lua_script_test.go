package storage

import (
	"errors"
	"testing"
)

func TestLuaScriptCRUDAndSessionOrder(t *testing.T) {
	s := newProfileTestStore(t)
	base, _ := s.CreateProfile("Base", "")
	main, _ := s.CreateProfile("Main", "")
	other, _ := s.CreateProfile("Other", "")
	sess, err := s.CreateSession("test", "localhost", 4000)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddProfileToSession(sess.ID, base.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.AddProfileToSession(sess.ID, main.ID, 1); err != nil {
		t.Fatal(err)
	}

	sc, created, err := s.PutLuaScript(main.ID, "zeta", "send('a')", "")
	if err != nil || !created || sc.Mode != "dry" {
		t.Fatalf("put new: %+v %v %v", sc, created, err)
	}
	if _, _, err := s.PutLuaScript(main.ID, "alpha", "x", "live"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PutLuaScript(base.ID, "base", "y", "off"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PutLuaScript(other.ID, "unrelated", "z", "live"); err != nil {
		t.Fatal(err)
	}
	// replace keeps the mode when none is given
	sc, created, err = s.PutLuaScript(main.ID, "alpha", "x2", "")
	if err != nil || created || sc.Mode != "live" || sc.Source != "x2" {
		t.Fatalf("replace: %+v %v %v", sc, created, err)
	}

	list, err := s.ListLuaScriptsForSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range list {
		names = append(names, l.Name)
	}
	if len(names) != 3 || names[0] != "alpha" || names[1] != "zeta" || names[2] != "base" {
		t.Fatalf("session order: %v (primary profile first, then by name)", names)
	}

	if err := s.SetLuaScriptMode(main.ID, "zeta", "live"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetLuaScript(main.ID, "zeta"); got.Mode != "live" {
		t.Fatalf("mode: %+v", got)
	}
	if err := s.SetLuaScriptMode(main.ID, "zeta", "loud"); err == nil {
		t.Fatal("bad mode accepted")
	}
	if err := s.DeleteLuaScript(main.ID, "zeta"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetLuaScript(main.ID, "zeta"); !errors.Is(err, ErrLuaScriptNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if err := s.DeleteLuaScript(main.ID, "zeta"); !errors.Is(err, ErrLuaScriptNotFound) {
		t.Fatalf("double delete: %v", err)
	}
	for _, bad := range []string{"", " x", "a/b", "tab\there"} {
		if _, _, err := s.PutLuaScript(main.ID, bad, "", ""); err == nil {
			t.Fatalf("name %q accepted", bad)
		}
	}
	if _, _, err := s.PutLuaScript(main.ID, "dup", "", "weird"); err == nil {
		t.Fatal("bad mode accepted on put")
	}
}

func TestLuaScriptsDeletedWithProfile(t *testing.T) {
	s := newProfileTestStore(t)
	p, _ := s.CreateProfile("Gone", "")
	if _, _, err := s.PutLuaScript(p.ID, "a", "x", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProfile(p.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListLuaScripts(p.ID); len(list) != 0 {
		t.Fatalf("scripts survived their profile: %+v", list)
	}
}

func TestStreamMudLinesFeedsOnlyServerOutputALuaScriptSaw(t *testing.T) {
	s := newProfileTestStore(t)
	sess, _ := s.CreateSession("test", "localhost", 4000)
	mud := func(text string, overlays ...LogOverlay) int64 {
		id, err := s.AppendLogEntryWithOverlays(sess.ID, "main", text, text, overlays)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := mud("A quiet test hall.")
	if _, err := s.AppendLogEntry(sess.ID, "main", "local echo", "local echo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendCopiedMudLogEntryWithOverlays(sess.ID, "chat", "A quiet test hall.", "A quiet test hall.", first, nil); err != nil {
		t.Fatal(err)
	}
	mud("spam from a gag rule", LogOverlay{OverlayType: "gag", SourceType: "substitute_rule", SourceID: "1"})
	mud("Group status: hidden by a script", LogOverlay{OverlayType: "gag", SourceType: "lua_script", SourceID: "poll"})
	last := mud("The lamp flickers.")

	var got []string
	_, truncated, err := s.StreamMudLines(sess.ID, SQLiteTime{}, SQLiteTime{}, first, last, 0, func(l MudLine) error {
		got = append(got, l.Text)
		if l.At.IsZero() {
			t.Fatal("line without time")
		}
		return nil
	})
	if err != nil || truncated {
		t.Fatal(err, truncated)
	}
	want := []string{"A quiet test hall.", "Group status: hidden by a script", "The lamp flickers."}
	if len(got) != len(want) {
		t.Fatalf("got %q want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	got = nil
	_, truncated, _ = s.StreamMudLines(sess.ID, SQLiteTime{}, SQLiteTime{}, 0, 0, 2, func(l MudLine) error { got = append(got, l.Text); return nil })
	if len(got) != 2 || !truncated {
		t.Fatalf("limit: %q %v", got, truncated)
	}
}

// While reused log ids exist (an archive rotation not healed yet) an id range
// could return an archived line and a newer main-database line with the same
// id: id-range replay is refused then, date ranges still work.
func TestStreamMudLinesRefusesIDRangeWhileIDsAreReused(t *testing.T) {
	s := newProfileTestStore(t)
	sess, _ := s.CreateSession("test", "localhost", 4000)
	id, _ := s.AppendLogEntryWithOverlays(sess.ID, "main", "A test line.", "A test line.", nil)
	s.logIDsReused.Store(true)
	defer s.logIDsReused.Store(false)
	if _, _, err := s.StreamMudLines(sess.ID, SQLiteTime{}, SQLiteTime{}, id, id, 0, func(MudLine) error { return nil }); !errors.Is(err, ErrLogIDsReused) {
		t.Fatalf("err = %v", err)
	}
	n := 0
	if _, _, err := s.StreamMudLines(sess.ID, SQLiteTime{}, SQLiteTime{}, 0, 0, 0, func(MudLine) error { n++; return nil }); err != nil || n != 1 {
		t.Fatalf("date range: %v %d", err, n)
	}
}

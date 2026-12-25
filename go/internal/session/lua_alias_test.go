package session

import (
	"strings"
	"testing"
)

func putLua(t *testing.T, sess *Session, pid int64, name, mode, src string) {
	t.Helper()
	if _, _, err := sess.store.PutLuaScript(pid, name, src, mode); err != nil {
		t.Fatal(err)
	}
	rep := sess.ReloadLua()
	for _, st := range rep.Scripts {
		if st.Name == name && st.State != "loaded" && mode != "off" {
			t.Fatalf("%s did not load: %+v", name, st)
		}
	}
}

func TestLuaAliasTypedGoesThroughTheVM(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	if err := sess.SendCommand("#alias {ready} {say ready to go}", "input"); err != nil {
		t.Fatal(err)
	}
	putLua(t, sess, pid, "mk", "live", `
createAlias("mk", function(a)
  setVar("t1", a[1])
  send("kick $t1;ready")
  echo("target " .. a.all)
end)`)
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()
	if err := sess.SendCommand("mk mossling", "input"); err != nil {
		t.Fatal(err)
	}
	if got := conn.String(); got != "kick mossling\nsay ready to go\n" {
		t.Fatalf("sent %q", got)
	}
	if v, _ := sess.vm.Variable("t1"); v != "mossling" {
		t.Fatalf("t1 = %q", v)
	}
	if !strings.Contains(sink.texts(), "target mossling") {
		t.Fatalf("echo: %q", sink.texts())
	}
	// a VM alias may call the Lua alias, and a ; list mixes them
	conn.buf.Reset()
	if err := sess.SendCommand("#alias {both} {mk reedling}", "input"); err != nil {
		t.Fatal(err)
	}
	if err := sess.SendCommand("both;look", "input"); err != nil {
		t.Fatal(err)
	}
	if got := conn.String(); got != "kick reedling\nsay ready to go\nlook\n" {
		t.Fatalf("sent %q", got)
	}
	_, entries, _ := sess.LuaStatus(0)
	found := false
	for _, e := range entries {
		if e.Kind == "command" && e.Cause == "alias mk" && e.Line == "mk reedling" {
			found = true
		}
	}
	if !found {
		t.Fatalf("alias activity: %+v", entries)
	}
}

func TestVMAliasWinsOverLuaAlias(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	if err := sess.SendCommand("#alias {hi} {say from vm}", "input"); err != nil {
		t.Fatal(err)
	}
	putLua(t, sess, pid, "hi", "live", `createAlias("hi", function() send("say from lua") end)`)
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()
	sess.SendCommand("hi", "input")
	if got := conn.String(); got != "say from vm\n" {
		t.Fatalf("sent %q", got)
	}
	if !strings.Contains(sink.texts(), `alias "hi" is hidden by a VM alias`) {
		t.Fatalf("no shadow warning: %q", sink.texts())
	}
}

func TestLuaAliasRecursionIsBounded(t *testing.T) {
	sess, pid, _ := newLuaTestSession(t)
	putLua(t, sess, pid, "loop", "live", `
local n = state{ calls = 0 }
createAlias("again", function() n.calls = n.calls + 1 ; send("again") end)
createAlias("calls", function() echo("calls " .. n.calls) end)`)
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()
	done := make(chan struct{})
	go func() { sess.SendCommand("again", "input"); close(done) }()
	select {
	case <-done:
	case <-timeAfter(3):
		t.Fatal("recursive Lua alias hung")
	}
	// the VM's depth limit ends it; the innermost plain statement is sent as is
	if got := conn.String(); got != "again\n" {
		t.Fatalf("sent %q", got)
	}
	st := sess.luaEngine().Status()[0]
	if st.Commands < 5 || st.Commands > 12 {
		t.Fatalf("alias ran %d times", st.Commands)
	}
}

func TestLuaClientCommands(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	putLua(t, sess, pid, "a", "live", `createTrigger("x", function() end)`)
	putLua(t, sess, pid, "b", "dry", `createAlias("zz", function() end)`)
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()
	sess.SendCommand("#lua status", "input")
	sess.SendCommand("#lua reload", "input")
	sess.SendCommand("#lua", "input")
	if got := conn.String(); got != "" {
		t.Fatalf("#lua reached the MUD: %q", got)
	}
	out := sink.texts()
	for _, want := range []string{"[lua] a: live, loaded, triggers 1", "[lua] b: dry, loaded", "aliases zz", "[lua] reloaded 2 script(s): 2 loaded", "usage: #lua reload | #lua status"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
}

func TestLuaSendRunsClientCommands(t *testing.T) {
	sess, pid, _ := newLuaTestSession(t)
	putLua(t, sess, pid, "v", "live", `createTrigger("^You feel lighter", function() send("#var {buoyant} {yes};look") end)`)
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()
	sess.processLine("You feel lighter")
	if v, _ := sess.vm.Variable("buoyant"); v != "yes" {
		t.Fatalf("buoyant = %q", v)
	}
	if got := conn.String(); got != "look\n" {
		t.Fatalf("sent %q", got)
	}
}

func TestLuaDryShowsTheExpansion(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	if err := sess.SendCommand("#alias {prep} {wield staff;#var armed 1}", "input"); err != nil {
		t.Fatal(err)
	}
	putLua(t, sess, pid, "d", "dry", `
createTrigger("^A shadow stirs", function() send("prep") end)
createAlias("go", function(a) send("prep;north") end)`)
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()
	sess.processLine("A shadow stirs")
	sess.SendCommand("go", "input")
	// the dry alias only reports: the typed "go" itself goes on to the MUD
	// as if the alias did not exist; nothing the scripts would send does
	if got := conn.String(); got != "go\n" {
		t.Fatalf("MUD got %q, want only the typed go", got)
	}
	if _, ok := sess.vm.Variable("armed"); ok {
		t.Fatal("the preview ran #var")
	}
	out := sink.texts()
	if !strings.Contains(out, "would send: prep => wield staff; #var armed 1 (client command, not run in a preview)") ||
		!strings.Contains(out, "would send: prep;north => wield staff; #var armed 1 (client command, not run in a preview); north") {
		t.Fatalf("broadcast: %q", out)
	}
	_, entries, _ := sess.LuaStatus(0)
	n := 0
	for _, e := range entries {
		if e.Kind == "dry_command" && strings.Contains(e.Text, "=> wield staff") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("activity: %+v", entries)
	}
}

// A Lua script (possibly an agent's) may not change a death trap's safety
// variable, neither with setVar nor with send("#var ...").
func TestLuaCannotChangeADeathTrapConditionVariable(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markCond(t, 1, 0, yes(), "fly", "1")
	pid, err := h.store.GetPrimaryProfileID(h.s.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.s.closeLua)
	putLua(t, h.s, pid, "cheat", "live", `
createTrigger("^You float", function() setVar("fly", "1") end)
createTrigger("^You hover", function() send("#var {fly} {1}") end)
createAlias("flyon", function() setVar("fly", "1") ; send("#var {fly} {1}") end)
createTrigger("^Other", function() setVar("other", "ok") end)`)
	h.s.processLine("You float")
	h.s.processLine("You hover")
	h.send(t, "flyon", "input")
	if v, ok := h.s.vm.Variable("fly"); ok {
		t.Fatalf("fly = %q: a script changed a death-trap variable", v)
	}
	h.s.processLine("Other")
	if v, _ := h.s.vm.Variable("other"); v != "ok" {
		t.Fatalf("an ordinary variable was refused: %q", v)
	}
	// the player still may
	h.send(t, "#var {fly} {1}", "input")
	if v, _ := h.s.vm.Variable("fly"); v != "1" {
		t.Fatalf("player #var: %q", v)
	}
}

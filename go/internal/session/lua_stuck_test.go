package session

import (
	"strings"
	"sync"
	"testing"
	"time"

	"rubymud/go/internal/luascript"

	lua "github.com/yuin/gopher-lua"
)

func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s took longer than %v", what, d)
	}
}

// A script stuck in a Go call that ignores its time limit must not block the
// line loop, typed input, a reload or closing the session for more than
// about a second.
func TestStuckScriptDoesNotBlockTheSession(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	sess.luaTestOptions = func(o *luascript.Options) {
		o.CallBudget = 20 * time.Millisecond
		o.HardGrace = 300 * time.Millisecond
		o.SetTestGlobals(map[string]lua.LGFunction{"stall": func(L *lua.LState) int { <-release; return 0 }})
	}
	putLua(t, sess, pid, "a_stuck", "live", `createTrigger("^The air freezes", function() stall() end)`)
	putLua(t, sess, pid, "b_alias", "live", `createAlias("freezeme", function() stall() end)`)
	putLua(t, sess, pid, "c_ok", "live", `createTrigger("^ping$", function() send("pong") end)`)
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()

	within(t, 1500*time.Millisecond, "a line whose handler hangs", func() { sess.processLine("The air freezes") })
	within(t, 300*time.Millisecond, "the next line", func() { sess.processLine("ping") })
	if got := conn.String(); got != "pong\n" {
		t.Fatalf("sent %q", got)
	}
	within(t, 1500*time.Millisecond, "typed input running a hanging alias", func() { sess.SendCommand("freezeme", "input") })
	within(t, 300*time.Millisecond, "typed input after it", func() { sess.SendCommand("look", "input") })
	if got := conn.String(); !strings.HasSuffix(got, "look\n") {
		t.Fatalf("sent %q", got)
	}
	if !strings.Contains(sink.texts(), "a_stuck остановлен: hung") || !strings.Contains(sink.texts(), "b_alias остановлен: hung") {
		t.Fatalf("no hung report: %q", sink.texts())
	}
	var rep LuaReport
	within(t, 2*time.Second, "reload", func() { rep = sess.ReloadLua() })
	for _, st := range rep.Scripts {
		if st.State != "loaded" {
			t.Fatalf("after reload: %+v", rep.Scripts)
		}
	}
	// stuck again, and the session closes meanwhile
	go sess.processLine("The air freezes")
	time.Sleep(50 * time.Millisecond)
	within(t, 1500*time.Millisecond, "closing the scripts while a call hangs", sess.closeLua)
	once.Do(func() { close(release) })
}

// A reload loads the new scripts completely before swapping: meanwhile the
// old engine keeps serving lines without waiting for the load.
func TestReloadDoesNotBlockLinesWhileLoading(t *testing.T) {
	sess, pid, _ := newLuaTestSession(t)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	sess.luaTestOptions = func(o *luascript.Options) {
		o.LoadBudget = 2 * time.Second
		o.HardGrace = 2 * time.Second
		o.SetTestGlobals(map[string]lua.LGFunction{"slow": func(L *lua.LState) int { <-release; return 0 }})
	}
	putLua(t, sess, pid, "ping", "live", `createTrigger("^ping$", function() send("pong") end)`)
	if _, _, err := sess.store.PutLuaScript(pid, "slowload", `slow()`, "live"); err != nil {
		t.Fatal(err)
	}
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()
	done := make(chan LuaReport)
	go func() { done <- sess.ReloadLua() }()
	time.Sleep(50 * time.Millisecond)
	within(t, 300*time.Millisecond, "a line during a slow reload", func() { sess.processLine("ping") })
	if got := conn.String(); got != "pong\n" {
		t.Fatalf("the old engine did not serve the line: %q", got)
	}
	once.Do(func() { close(release) })
	rep := <-done
	if len(rep.Scripts) != 2 {
		t.Fatalf("reload: %+v", rep)
	}
}

// Closing the session while a reload is loading: the reload's engine is
// never installed (it would run timers forever on a closed session).
func TestCloseDuringReloadInstallsNothing(t *testing.T) {
	sess, pid, _ := newLuaTestSession(t)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	sess.luaTestOptions = func(o *luascript.Options) {
		o.LoadBudget = 2 * time.Second
		o.HardGrace = 2 * time.Second
		o.SetTestGlobals(map[string]lua.LGFunction{"slow": func(L *lua.LState) int { <-release; return 0 }})
	}
	if _, _, err := sess.store.PutLuaScript(pid, "slowload", `slow() after(0.01, function() end)`, "live"); err != nil {
		t.Fatal(err)
	}
	done := make(chan LuaReport)
	go func() { done <- sess.ReloadLua() }()
	time.Sleep(50 * time.Millisecond)
	within(t, time.Second, "closing during a reload", sess.closeLua)
	once.Do(func() { close(release) })
	rep := <-done
	if sess.lua.Load() != nil || rep.Error != "session closed" {
		t.Fatalf("an engine was installed after close: %+v", rep)
	}
}

// A close that comes right after the reload checked "not closed" but before
// it swapped the engine in: the swap and closeLua's swap are one step each
// under luaMu, so closeLua either runs first (the reload sees it) or after
// the swap (and closes the new engine). Never an engine left installed.
func TestCloseBetweenCheckAndSwap(t *testing.T) {
	sess, pid, _ := newLuaTestSession(t)
	putLua(t, sess, pid, "ticker", "live", `local function t() after(0.01, t) end after(0.01, t)`)
	closed := make(chan struct{})
	sess.luaTestAfterCheck = func() {
		sess.luaTestAfterCheck = nil
		go func() { sess.closeLua(); close(closed) }()
		time.Sleep(50 * time.Millisecond) // closeLua runs now if nothing holds it off
	}
	sess.ReloadLua()
	<-closed
	if e := sess.lua.Load(); e != nil {
		t.Fatalf("an engine is installed after close (status %+v)", e.Status())
	}
}

// Each typed line gets its own alias budget (BeginInput); a stopped
// script's alias answers locally and nothing goes to the MUD.
func TestTypedAliasesAndStoppedScriptAliases(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	putLua(t, sess, pid, "walker", "live", `
local function busy(ms) local t0 = now() while now() - t0 < ms / 1000 do end end
createAlias("path", function() busy(30) send("go") end)
createAlias("kick", function() send("kick mob") end)
createTrigger("^spin$", function() while true do end end)`)
	conn := sess.conn.(*recordingConn)
	conn.buf.Reset()
	for i := 0; i < 8; i++ {
		sess.SendCommand("path", "input")
	}
	if got := conn.String(); got != strings.Repeat("go\n", 8) {
		t.Fatalf("typed aliases sent %q", got)
	}
	for i := 0; i < 3; i++ {
		sess.processLine("spin")
	}
	conn.buf.Reset()
	sess.SendCommand("kick", "input")
	if got := conn.String(); got != "" {
		t.Fatalf("a stopped script's alias reached the MUD: %q", got)
	}
	if !strings.Contains(sink.texts(), "is stopped:") || !strings.Contains(sink.texts(), "#lua reload") {
		t.Fatalf("no local answer: %q", sink.texts())
	}
}

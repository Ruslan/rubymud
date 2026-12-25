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

	within(t, time.Second, "a line whose handler hangs", func() { sess.processLine("The air freezes") })
	within(t, 200*time.Millisecond, "the next line", func() { sess.processLine("ping") })
	if got := conn.String(); got != "pong\n" {
		t.Fatalf("sent %q", got)
	}
	within(t, time.Second, "typed input running a hanging alias", func() { sess.SendCommand("freezeme", "input") })
	within(t, 200*time.Millisecond, "typed input after it", func() { sess.SendCommand("look", "input") })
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
	within(t, time.Second, "closing the scripts while a call hangs", sess.closeLua)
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
	within(t, 200*time.Millisecond, "a line during a slow reload", func() { sess.processLine("ping") })
	if got := conn.String(); got != "pong\n" {
		t.Fatalf("the old engine did not serve the line: %q", got)
	}
	once.Do(func() { close(release) })
	rep := <-done
	if len(rep.Scripts) != 2 {
		t.Fatalf("reload: %+v", rep)
	}
}

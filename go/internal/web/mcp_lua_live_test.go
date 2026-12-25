package web

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// fakeMUD is a loopback MUD: it records what the client sends and pushes
// lines to it.
type fakeMUD struct {
	ln   net.Listener
	mu   sync.Mutex
	conn net.Conn
	got  bytes.Buffer
}

func startFakeMUD(t *testing.T) *fakeMUD {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &fakeMUD{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		m.mu.Lock()
		m.conn = conn
		m.mu.Unlock()
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			m.mu.Lock()
			m.got.Write(buf[:n])
			m.mu.Unlock()
		}
	}()
	return m
}

func (m *fakeMUD) port() int { return m.ln.Addr().(*net.TCPAddr).Port }

func (m *fakeMUD) push(t *testing.T, line string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		c := m.conn
		m.mu.Unlock()
		if c != nil {
			if _, err := c.Write([]byte(line + "\r\n")); err != nil {
				t.Fatal(err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("client never connected")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (m *fakeMUD) received() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.got.String()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// setupLiveLuaServer connects a real session (session.Manager.Connect) to a
// loopback fake MUD and serves MCP for it.
func setupLiveLuaServer(t *testing.T) (*Server, int64, *fakeMUD) {
	t.Helper()
	mud := startFakeMUD(t)
	db, err := gorm.Open(sqlite.Open("file:"+uuid.New().String()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.MigrateForTest(db); err != nil {
		t.Fatal(err)
	}
	store := storage.NewTestStore(db)
	rec, err := store.CreateSession("live", "127.0.0.1", mud.port())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureSessionProfiles(rec.ID, rec.Name); err != nil {
		t.Fatal(err)
	}
	manager := session.NewManager(store)
	if _, err := manager.Connect(rec.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Disconnect(rec.ID) })
	s, err := New("127.0.0.1:0", manager, store, os.TempDir(), BasicAuth{}, MCPConfig{Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return s, rec.ID, mud
}

// Stage C of the Lua prototype: an agent puts a script in dry mode, sees what
// it would send on live lines, switches it live and real commands go out.
func TestMCPLuaDryThenLiveEndToEnd(t *testing.T) {
	s, sid, mud := setupLiveLuaServer(t)
	src := `createTrigger("^%1 appears from the mist", function(v)
  send("greet " .. v[1])
  after(0.05, function() send("bow") end, "bow")
end)`
	res := callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "name": "greeter", "source": src}))
	if text := toolText(t, res); res["isError"] == true || !strings.Contains(text, "mode=dry state=loaded") {
		t.Fatalf("put: %s", text)
	}

	mud.push(t, "A lantern ghost appears from the mist")
	var status string
	waitFor(t, "dry_command entries in mud_lua_status", func() bool {
		status = toolText(t, callTool(t, s, "mud_lua_status", fmt.Sprintf(`{"session_id":%d}`, sid)))
		return strings.Contains(status, `dry_command "greet A lantern ghost" <- line "A lantern ghost appears from the mist"`) &&
			strings.Contains(status, `dry_command "bow" cause=timer bow`)
	})
	if !strings.Contains(status, "dry=2") {
		t.Fatalf("status counters: %s", status)
	}
	time.Sleep(100 * time.Millisecond)
	if got := mud.received(); strings.Contains(got, "greet") || strings.Contains(got, "bow") {
		t.Fatalf("a dry script reached the MUD: %q", got)
	}
	var cursor int64
	fmt.Sscanf(status[strings.Index(status, "cursor=")+len("cursor="):], "%d", &cursor)

	res = callTool(t, s, "mud_lua_set_mode", luaArgs(t, map[string]any{"session_id": sid, "name": "greeter", "mode": "live"}))
	if text := toolText(t, res); res["isError"] == true || !strings.Contains(text, "mode=live state=loaded") {
		t.Fatalf("set_mode: %s", text)
	}
	mud.push(t, "A paper crane appears from the mist")
	// the line's command right after the line, the timer's through the
	// session command queue (source lua)
	waitFor(t, "live commands at the MUD", func() bool {
		got := mud.received()
		return strings.Contains(got, "greet A paper crane\n") && strings.Contains(got, "bow\n")
	})
	got := mud.received()
	if strings.Index(got, "greet A paper crane") > strings.Index(got, "bow") {
		t.Fatalf("order: %q", got)
	}
	status = toolText(t, callTool(t, s, "mud_lua_status", fmt.Sprintf(`{"session_id":%d,"since":%d}`, sid, cursor)))
	if !strings.Contains(status, `command "greet A paper crane" <- line "A paper crane appears from the mist"`) || strings.Contains(status, "lantern ghost") {
		t.Fatalf("live status: %s", status)
	}
}

// An agent's mud_send_command runs a script alias like typed input; #lua
// commands stay local.
func TestMCPSendCommandRunsLuaAlias(t *testing.T) {
	s, sid, mud := setupLiveLuaServer(t)
	src := `createAlias("salute", function(a) setVar("saluted", a[1]) ; send("bow to $saluted") end)`
	if res := callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "name": "salute", "source": src, "mode": "live"})); res["isError"] == true {
		t.Fatal(toolText(t, res))
	}
	mud.push(t, "Welcome to the test hall.") // the client is connected and reading
	res := callTool(t, s, "mud_send_command", luaArgs(t, map[string]any{"session_id": sid, "command": "salute Tilda;#lua status", "sync": 0}))
	if res["isError"] == true {
		t.Fatal(toolText(t, res))
	}
	waitFor(t, "the alias command at the MUD", func() bool { return strings.Contains(mud.received(), "bow to Tilda\n") })
	if strings.Contains(mud.received(), "#lua") || strings.Contains(mud.received(), "salute") {
		t.Fatalf("the MUD got %q", mud.received())
	}
}

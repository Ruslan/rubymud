package session

import (
	"strings"
	"sync"
	"testing"
	"time"

	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type msgSink struct {
	mu   sync.Mutex
	msgs []ServerMsg
}

func (m *msgSink) add(msg ServerMsg) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = append(m.msgs, msg)
	return nil
}

func (m *msgSink) texts() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	for _, msg := range m.msgs {
		for _, e := range msg.Entries {
			b.WriteString(e.Text + "\n")
		}
	}
	return b.String()
}

func (m *msgSink) panels() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, msg := range m.msgs {
		if msg.Type == "script_panels" {
			out = append(out, string(msg.Panels))
		}
	}
	return out
}

// newLuaTestSession is a session on the real schema (storage migrations), so
// the death-trap variable guard reads real (empty) map tables.
func newLuaTestSession(t *testing.T) (*Session, int64, *msgSink) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.New().String()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.MigrateForTest(db); err != nil {
		t.Fatal(err)
	}
	store := storage.NewTestStore(db)
	rec, err := store.CreateSession("lua", "localhost", 4000)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := store.CreateProfile("Main", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddProfileToSession(rec.ID, profile.ID, 0); err != nil {
		t.Fatal(err)
	}
	sess := &Session{sessionID: rec.ID, conn: &recordingConn{}, store: store, vm: vm.New(store, rec.ID), clients: map[int]clientSink{}}
	sink := &msgSink{}
	sess.AttachClient("lua-test", sink.add)
	t.Cleanup(sess.closeLua)
	return sess, profile.ID, sink
}

func TestLuaDBScriptSendsCommandAttributedToLine(t *testing.T) {
	sess, pid, _ := newLuaTestSession(t)
	if _, _, err := sess.store.PutLuaScript(pid, "assist", `createTrigger("^%1 attacks you", function(v) send("kick " .. v[1]) end)`, "live"); err != nil {
		t.Fatal(err)
	}
	rep := sess.ReloadLua()
	if len(rep.Scripts) != 1 || rep.Scripts[0].State != "loaded" {
		t.Fatalf("reload: %+v", rep)
	}
	sess.processLine("Mossback attacks you")
	if got := sess.conn.(*recordingConn).String(); got != "kick Mossback\n" {
		t.Fatalf("sent %q", got)
	}
	_, entries, _ := sess.LuaStatus(0)
	var found bool
	for _, e := range entries {
		if e.Kind == "command" && e.Script == "assist" && e.Text == "kick Mossback" && e.Line == "Mossback attacks you" && e.Cause == "line" {
			found = true
		}
	}
	if !found {
		t.Fatalf("activity: %+v", entries)
	}
}

func TestLuaGagHidesLineButStoresIt(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	if _, _, err := sess.store.PutLuaScript(pid, "quiet", `createTrigger("^Party status:", function() gag() ; echo("summary") end)`, "live"); err != nil {
		t.Fatal(err)
	}
	sess.ReloadLua()
	sess.processLine("Party status: all fine")
	sess.processLine("A visible line")
	out := sink.texts()
	if strings.Contains(out, "Party status") || !strings.Contains(out, "summary") || !strings.Contains(out, "A visible line") {
		t.Fatalf("broadcast: %q", out)
	}
	logs, err := sess.store.RecentLogs(sess.sessionID, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range logs {
		if strings.Contains(l.PlainText, "Party status") {
			t.Fatalf("gagged line is visible in the log reads: %+v", l)
		}
	}
	var stored int64
	sess.store.DB().Raw(`SELECT count(*) FROM log_entries e JOIN log_overlays o ON o.log_entry_id = e.id
		WHERE e.plain_text = 'Party status: all fine' AND o.overlay_type = 'gag' AND o.source_type = 'lua_script'`).Scan(&stored)
	if stored != 1 {
		t.Fatalf("gagged line stored with its overlay: %d", stored)
	}
}

func TestLuaDryModeRecordsOnly(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	if _, _, err := sess.store.PutLuaScript(pid, "probe", `createTrigger("^You are hungry", function() send("eat bread") ; setVar("hunger", "1") end)`, "dry"); err != nil {
		t.Fatal(err)
	}
	sess.ReloadLua()
	sess.processLine("You are hungry")
	if got := sess.conn.(*recordingConn).String(); got != "" {
		t.Fatalf("dry script sent %q", got)
	}
	if _, ok := sess.vm.Variable("hunger"); ok {
		t.Fatal("dry script wrote a variable")
	}
	if !strings.Contains(sink.texts(), "[lua dry] probe would send: eat bread") {
		t.Fatalf("broadcast: %q", sink.texts())
	}
	rep, entries, _ := sess.LuaStatus(0)
	if rep.Scripts[0].DryCommands != 2 {
		t.Fatalf("status: %+v", rep.Scripts)
	}
	n := 0
	for _, e := range entries {
		if e.Kind == "dry_command" && e.Line == "You are hungry" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("activity: %+v", entries)
	}
}

func TestLuaSetVarWritesVMVariable(t *testing.T) {
	sess, pid, _ := newLuaTestSession(t)
	if _, _, err := sess.store.PutLuaScript(pid, "v", `createTrigger("^Target: %1$", function(v) setVar("t1", v[1]) end)`, "live"); err != nil {
		t.Fatal(err)
	}
	sess.ReloadLua()
	sess.processLine("Target: lantern spirit")
	if v, ok := sess.vm.Variable("t1"); !ok || v != "lantern spirit" {
		t.Fatalf("t1 = %q %v", v, ok)
	}
}

func TestLuaReloadClearsPanels(t *testing.T) {
	sess, pid, sink := newLuaTestSession(t)
	if _, _, err := sess.store.PutLuaScript(pid, "p", `panel("Box", function() return lines{"hi"} end)`, "live"); err != nil {
		t.Fatal(err)
	}
	sess.ReloadLua()
	if p := sink.panels(); len(p) == 0 || !strings.Contains(p[len(p)-1], `"Box"`) {
		t.Fatalf("panels: %v", p)
	}
	if err := sess.store.SetLuaScriptMode(pid, "p", "off"); err != nil {
		t.Fatal(err)
	}
	sess.NotifySettingsChanged("lua")
	if p := sink.panels(); p[len(p)-1] != `{"panels":[]}` {
		t.Fatalf("panels after off: %v", p)
	}
	if err := sess.store.DeleteLuaScript(pid, "p"); err != nil {
		t.Fatal(err)
	}
	sess.ReloadLua()
	if sess.luaEngine() != nil {
		t.Fatal("engine kept without scripts")
	}
	if p := sink.panels(); p[len(p)-1] != `{"panels":[]}` {
		t.Fatalf("panels after delete: %v", p)
	}
}

func timeAfter(sec int) <-chan time.Time { return time.After(time.Duration(sec) * time.Second) }

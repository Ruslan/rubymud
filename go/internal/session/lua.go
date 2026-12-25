package session

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"rubymud/go/internal/luascript"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

// Lua scripting (prototype, branch proto/lua). The session runs the scripts of
// all its active profiles (storage.ListLuaScriptsForSession) plus, as a
// development override, every *.lua file of MUDHOST_LUA_DIR (mode live).
// ReloadLua rebuilds the engine without restarting the session.

const luaActivityCap = 300

// LuaActivity is one entry of the session's Lua activity log.
type LuaActivity struct {
	Seq    int64     `json:"seq"`
	Time   time.Time `json:"time"`
	Script string    `json:"script"`
	Kind   string    `json:"kind"`
	Text   string    `json:"text"`
	Cause  string    `json:"cause,omitempty"`
	// Line is the MUD line (or typed line) that caused it.
	Line string `json:"line,omitempty"`
}

type luaActivityLog struct {
	mu      sync.Mutex
	entries []LuaActivity // ring, oldest first after wrap handling
	nextSeq int64
}

func (l *luaActivityLog) add(a LuaActivity) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.nextSeq++
	a.Seq = l.nextSeq
	if len(l.entries) >= luaActivityCap {
		copy(l.entries, l.entries[1:])
		l.entries = l.entries[:len(l.entries)-1]
	}
	l.entries = append(l.entries, a)
}

// since returns the entries after cursor and the cursor of the newest one.
func (l *luaActivityLog) since(cursor int64) ([]LuaActivity, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []LuaActivity
	for _, e := range l.entries {
		if e.Seq > cursor {
			out = append(out, e)
		}
	}
	return out, l.nextSeq
}

// LuaReport is the result of ReloadLua and the per-session part of a status.
type LuaReport struct {
	SessionID int64                     `json:"session_id"`
	Scripts   []luascript.ScriptStatus  `json:"scripts"`
	Load      []LuaActivity             `json:"load,omitempty"` // what the load printed/reported
	Frame     json.RawMessage           `json:"frame,omitempty"`
	Error     string                    `json:"error,omitempty"`
}

func (s *Session) luaLog() *luaActivityLog {
	s.luaMu.Lock()
	defer s.luaMu.Unlock()
	if s.luaActivity == nil {
		s.luaActivity = &luaActivityLog{}
	}
	return s.luaActivity
}

// luaEngine is the running engine, nil without scripts. Lock-free: the line
// path reads it for every MUD line.
func (s *Session) luaEngine() *luascript.Engine { return s.lua.Load() }

// luaSources lists the scripts to run: DB scripts of the active profiles in
// session order, then the MUDHOST_LUA_DIR files.
func (s *Session) luaSources() ([]luascript.Source, error) {
	var out []luascript.Source
	if s.store != nil {
		rows, err := s.store.ListLuaScriptsForSession(s.sessionID)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			mode, ok := luascript.ParseMode(r.Mode)
			if !ok {
				mode = luascript.ModeOff
			}
			out = append(out, luascript.Source{Name: r.Name, Code: r.Source, Mode: mode, ProfileID: r.ProfileID})
		}
	}
	if dir := os.Getenv("MUDHOST_LUA_DIR"); dir != "" {
		files, err := luascript.DirSources(dir)
		if err != nil {
			log.Printf("lua: %s: %v", dir, err)
		}
		out = append(out, files...)
	}
	return out, nil
}

// startLua loads the scripts when the session starts.
func (s *Session) startLua() {
	s.ReloadLua()
}

// ReloadLua rebuilds the session's Lua engine from the database (and the dev
// directory), closes the old one and broadcasts the new panels frame (an empty
// one when no panels remain, so browsers clear).
func (s *Session) ReloadLua() LuaReport {
	s.luaReloadMu.Lock()
	defer s.luaReloadMu.Unlock()
	report := LuaReport{SessionID: s.sessionID}
	srcs, err := s.luaSources()
	if err != nil {
		report.Error = err.Error()
		log.Printf("lua: list scripts: %v", err)
		return report
	}
	old := s.lua.Load()
	if len(srcs) == 0 {
		s.lua.Store(nil)
		if old != nil {
			old.Close()
			s.broadcastMsg(ServerMsg{Type: "script_panels", Panels: json.RawMessage(`{"panels":[]}`)})
		}
		return report
	}
	var engine *luascript.Engine
	engine = luascript.New(luascript.Options{
		RealTimers: true,
		OnFrame: func(frame []byte) {
			// Only the current engine draws: a frame rendered while the
			// engine is replaced must not overwrite the new one.
			if cur := s.lua.Load(); cur == nil || cur == engine {
				s.broadcastMsg(ServerMsg{Type: "script_panels", Panels: json.RawMessage(append([]byte(nil), frame...))})
			}
		},
		OnAsync: func(out luascript.Output) {
			if s.lua.Load() == engine {
				s.applyLuaAsync(out)
			}
		},
		GetVar: s.luaGetVar,
	})
	// Publish first so the first frame (rendered by Load) is broadcast.
	s.lua.Store(engine)
	if old != nil {
		old.Close()
	}
	out := engine.Load(srcs)
	before := s.luaLog().nextSeqSnapshot()
	s.applyLuaAsync(out)
	report.Load, _ = s.luaLog().since(before)
	report.Scripts = engine.Status()
	report.Frame = json.RawMessage(engine.Frame())
	return report
}

func (l *luaActivityLog) nextSeqSnapshot() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nextSeq
}

func (s *Session) luaGetVar(name string) (string, bool) {
	if s.vm == nil {
		return "", false
	}
	return s.vm.Variable(name)
}

// LuaStatus reports the running scripts, the current frame and the activity
// after cursor (0: all retained), with the cursor to pass next time.
func (s *Session) LuaStatus(cursor int64) (LuaReport, []LuaActivity, int64) {
	report := LuaReport{SessionID: s.sessionID}
	if e := s.luaEngine(); e != nil {
		report.Scripts = e.Status()
		report.Frame = json.RawMessage(e.Frame())
	}
	entries, next := s.luaLog().since(cursor)
	return report, entries, next
}

// recordLua writes the actions to the activity log.
func (s *Session) recordLua(out luascript.Output, line string) {
	if len(out.Actions) == 0 {
		return
	}
	lg := s.luaLog()
	for _, a := range out.Actions {
		lg.add(LuaActivity{Time: a.At, Script: a.Script, Kind: string(a.Kind), Text: a.Text, Cause: a.Cause, Line: line})
	}
}

// luaDisplay is the local line an action prints, if any.
func luaDisplay(a luascript.Action) (string, bool) {
	switch a.Kind {
	case luascript.KindEcho:
		return a.Text, true
	case luascript.KindLoad:
		suffix := ""
		if a.Text != "loaded" {
			suffix = " (dry)"
		}
		return fmt.Sprintf("\x1b[36m[lua] %s загружен%s\x1b[0m", a.Script, suffix), true
	case luascript.KindError:
		if a.Silent {
			return "", false
		}
		return fmt.Sprintf("\x1b[31m[lua] %s: %s\x1b[0m", a.Script, a.Text), true
	case luascript.KindStopped:
		return fmt.Sprintf("\x1b[31m[lua] %s остановлен: %s\x1b[0m", a.Script, a.Text), true
	case luascript.KindDryCommand:
		return fmt.Sprintf("\x1b[2m[lua dry] %s would send: %s\x1b[0m", a.Script, a.Text), true
	}
	return "", false
}

// applyLuaVars applies live setVar() calls the way #var does.
func (s *Session) applyLuaVars(out luascript.Output) bool {
	if len(out.Vars) == 0 || s.vm == nil {
		return false
	}
	for _, v := range out.Vars {
		if err := s.vm.SetVariable(v.Name, v.Value); err != nil {
			log.Printf("lua setVar %s: %v", v.Name, err)
		}
	}
	return true
}

// applyLuaAsync applies output that no MUD line caused (load, timers, a
// deferred render): commands go through the command queue (source "lua",
// the typed-input pipeline), local lines are printed at once.
func (s *Session) applyLuaAsync(out luascript.Output) {
	s.recordLua(out, "")
	if s.applyLuaVars(out) {
		s.BroadcastVariables()
	}
	for _, a := range out.Actions {
		if text, ok := luaDisplay(a); ok {
			s.BroadcastResult(vm.Result{Text: text, Kind: vm.ResultEcho})
		}
		if a.Kind == luascript.KindCommand {
			s.queueLuaCommand(a.Script, a.Text)
		}
	}
}

func (s *Session) queueLuaCommand(script, cmd string) {
	select {
	case s.cmdQueue <- cmdItem{line: cmd, source: "lua"}:
	default:
		log.Printf("lua: command queue full, dropped %q", cmd)
		s.luaLog().add(LuaActivity{Time: time.Now(), Script: script, Kind: string(luascript.KindError), Text: "command queue full, dropped: " + cmd})
	}
}

// applyLuaLine applies the output of a MUD line's handlers after the line was
// stored: commands go through the same path as VM trigger commands (VM
// expansion, the death-trap guard, the command hint on the causing line);
// the local lines are returned to print after the line.
func (s *Session) applyLuaLine(out luascript.Output, line string, entryID int64, buffer string, send func(string, int64, string) error) (echoes []string, varsChanged bool) {
	s.recordLua(out, line)
	varsChanged = s.applyLuaVars(out)
	var effects []vm.Effect
	for _, a := range out.Actions {
		if text, ok := luaDisplay(a); ok {
			echoes = append(echoes, text)
		}
		if a.Kind == luascript.KindCommand {
			effects = append(effects, vm.Effect{Type: "send", Command: a.Text})
		}
	}
	if len(effects) > 0 {
		_, changed := s.vm.ApplyEffects(effects, entryID, buffer, send, s.BroadcastResult)
		varsChanged = varsChanged || changed
	}
	return echoes, varsChanged
}

// luaGagOverlay hides a line a script gagged, the way a #gag rule's overlay
// does (stored, never shown).
func luaGagOverlay(out luascript.Output) storage.LogOverlay {
	script := ""
	for _, a := range out.Actions {
		if a.Kind == luascript.KindGag {
			script = a.Script
			break
		}
	}
	payload, _ := json.Marshal(map[string]string{"script": script})
	return storage.LogOverlay{OverlayType: "gag", Layer: 0, PayloadJSON: string(payload), SourceType: "lua_script", SourceID: script}
}

// ScriptPanelsFrame is the last Lua panel frame, replayed to a browser that
// attaches after it was sent.
func (s *Session) ScriptPanelsFrame() (ServerMsg, bool) {
	e := s.luaEngine()
	if e == nil {
		return ServerMsg{}, false
	}
	frame := e.Frame()
	if frame == nil {
		return ServerMsg{}, false
	}
	return ServerMsg{Type: "script_panels", Panels: json.RawMessage(frame)}, true
}

func (s *Session) closeLua() {
	s.luaReloadMu.Lock()
	defer s.luaReloadMu.Unlock()
	if e := s.lua.Swap(nil); e != nil {
		e.Close()
	}
}

package session

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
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
	SessionID int64                    `json:"session_id"`
	Scripts   []luascript.ScriptStatus `json:"scripts"`
	Load      []LuaActivity            `json:"load,omitempty"` // what the load printed/reported
	Frame     json.RawMessage          `json:"frame,omitempty"`
	Error     string                   `json:"error,omitempty"`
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
	if s.vm != nil {
		s.vm.SetLuaAliases(s)
	}
	out := engine.Load(srcs)
	before := s.luaLog().nextSeqSnapshot()
	s.applyLuaAsync(out)
	s.warnShadowedAliases(engine)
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

// applyLuaVars applies live setVar() calls the way #var does. A death trap's
// safety-condition variable is refused, as for an agent's line: scripts may be
// written by an agent.
func (s *Session) applyLuaVars(out luascript.Output, line string) bool {
	if len(out.Vars) == 0 || s.vm == nil {
		return false
	}
	guard := s.dtConditionVarGuard()
	changed := false
	for _, v := range out.Vars {
		if guard != nil && guard(v.Name) {
			s.luaRefuse(v.Script, line, fmt.Sprintf("setVar {%s}: not changed — a death trap's safety condition reads this variable, and only the player may change it", v.Name))
			continue
		}
		if err := s.vm.SetVariable(v.Name, v.Value); err != nil {
			s.luaRefuse(v.Script, line, fmt.Sprintf("setVar {%s}: %v", v.Name, err))
			continue
		}
		changed = true
	}
	return changed
}

// luaRefuse reports a host-side refusal of a script's request.
func (s *Session) luaRefuse(script, line, text string) {
	s.luaLog().add(LuaActivity{Time: time.Now(), Script: script, Kind: string(luascript.KindError), Text: text, Line: line})
	s.BroadcastResult(vm.Result{Text: fmt.Sprintf("\x1b[31m[lua] %s: %s\x1b[0m", script, text), Kind: vm.ResultEcho})
}

// expandLuaDry adds to each dry command what typed input would expand it to
// (aliases, $vars, ; lists), computed without running anything.
func expandLuaDry(out *luascript.Output, preview func(string) []string) {
	if preview == nil {
		return
	}
	for i, a := range out.Actions {
		if a.Kind != luascript.KindDryCommand || strings.HasPrefix(a.Text, "setVar(") {
			continue
		}
		exp := preview(a.Text)
		if len(exp) == 1 && exp[0] == a.Text {
			continue
		}
		joined := strings.Join(exp, "; ")
		if joined == "" {
			joined = "(nothing)"
		}
		out.Actions[i].Text = a.Text + " => " + joined
	}
}

func (s *Session) previewFunc() func(string) []string {
	if s.vm == nil {
		return nil
	}
	return s.vm.PreviewInput
}

// applyLuaAsync applies output that no MUD line caused (load, timers, a
// deferred render): commands go through the command queue (source "lua",
// the typed-input pipeline), local lines are printed at once.
func (s *Session) applyLuaAsync(out luascript.Output) {
	expandLuaDry(&out, s.previewFunc())
	s.recordLua(out, "")
	if s.applyLuaVars(out, "") {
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
// stored: commands go through the typed-input pipeline like VM trigger
// commands (aliases, $vars, # commands; the death-trap guard and the command
// hint on the causing line), with the death-trap variable guard of an agent's
// line; the local lines are returned to print after the line.
func (s *Session) applyLuaLine(out luascript.Output, line string, entryID int64, buffer string, send func(string, int64, string) error) (echoes []string, varsChanged bool) {
	expandLuaDry(&out, s.previewFunc())
	s.recordLua(out, line)
	varsChanged = s.applyLuaVars(out, line)
	var guard func(string) bool
	guarded := false
	for _, a := range out.Actions {
		if text, ok := luaDisplay(a); ok {
			echoes = append(echoes, text)
		}
		if a.Kind != luascript.KindCommand {
			continue
		}
		if !guarded {
			guard, guarded = s.dtConditionVarGuard(), true
		}
		results, refused := s.vm.ProcessInputDetailedProtected(a.Text, guard)
		for _, name := range refused {
			s.luaLog().add(LuaActivity{Time: time.Now(), Script: a.Script, Kind: string(luascript.KindError), Text: "not changed (death-trap condition variable): $" + name, Line: line})
		}
		for _, r := range results {
			varsChanged = varsChanged || r.VariablesChanged
			if r.Kind == vm.ResultCommand {
				if strings.TrimSpace(r.Text) == "" {
					continue
				}
				if err := send(r.Text, entryID, buffer); err != nil {
					log.Printf("lua send %q: %v", r.Text, err)
				}
				continue
			}
			s.BroadcastResult(r)
		}
	}
	return echoes, varsChanged
}

// HasLuaAlias is the VM's check for a Lua alias (vm.LuaAliases).
func (s *Session) HasLuaAlias(name string) bool {
	e := s.luaEngine()
	return e != nil && e.HasAlias(name)
}

// RunLuaAlias runs a script alias for a typed statement (vm.LuaAliases). It is
// called with the VM lock held: the engine never calls back into the VM, the
// commands and variable writes are returned for the VM to apply, and the
// death-trap guard is read from the database (no map lock under the VM lock).
func (s *Session) RunLuaAlias(name string, args []string, line string, preview func(string) []string) (vm.LuaAliasResult, bool) {
	e := s.luaEngine()
	if e == nil {
		return vm.LuaAliasResult{}, false
	}
	out, ok := e.RunAlias(name, args, line)
	if !ok {
		return vm.LuaAliasResult{}, false
	}
	expandLuaDry(&out, preview)
	s.recordLua(out, line)
	var res vm.LuaAliasResult
	for _, a := range out.Actions {
		if text, ok := luaDisplay(a); ok {
			res.Echoes = append(res.Echoes, text)
		}
		if a.Kind == luascript.KindCommand {
			res.Commands = append(res.Commands, a.Text)
		}
	}
	for _, v := range out.Vars {
		res.Vars = append(res.Vars, [2]string{v.Name, v.Value})
	}
	if len(res.Commands) > 0 || len(res.Vars) > 0 {
		res.Protected = s.dtConditionVarGuardFromStore()
	}
	return res, true
}

// dtConditionVarGuardFromStore is dtConditionVarGuard from the stored
// conditions only. A failed read protects every variable.
func (s *Session) dtConditionVarGuardFromStore() func(string) bool {
	if s.store == nil {
		return nil
	}
	setID, ok, err := s.store.GetActiveMapSetID(s.sessionID)
	if err != nil {
		return func(string) bool { return true }
	}
	if !ok {
		return nil
	}
	vars, err := s.store.DTConditionVarsInSet(setID)
	if err != nil {
		return func(string) bool { return true }
	}
	if len(vars) == 0 {
		return nil
	}
	return func(name string) bool {
		_, ok := vars[name]
		return ok
	}
}

// runLuaClientCommand runs "#lua reload" and "#lua status".
func (s *Session) runLuaClientCommand(args string) []string {
	word := ""
	if f := strings.Fields(args); len(f) > 0 {
		word = f[0]
	}
	switch word {
	case "reload":
		rep := s.ReloadLua()
		if rep.Error != "" {
			return []string{"\x1b[31m[lua] reload failed: " + rep.Error + "\x1b[0m"}
		}
		counts := map[string]int{}
		for _, st := range rep.Scripts {
			counts[st.State]++
		}
		return []string{fmt.Sprintf("\x1b[36m[lua] reloaded %d script(s): %d loaded, %d with errors, %d off\x1b[0m",
			len(rep.Scripts), counts[luascript.StateLoaded], counts[luascript.StateError]+counts[luascript.StateStopped], counts[luascript.StateOff])}
	case "status":
		e := s.luaEngine()
		if e == nil {
			return []string{"[lua] no scripts"}
		}
		var lines []string
		for _, st := range e.Status() {
			line := fmt.Sprintf("[lua] %s: %s, %s", st.Name, st.Mode, st.State)
			if st.State == luascript.StateLoaded {
				line += fmt.Sprintf(", triggers %d, timers %d, commands %d, dry %d, errors %d", st.Triggers, st.Timers, st.Commands, st.DryCommands, st.Errors)
			}
			if len(st.Aliases) > 0 {
				line += ", aliases " + strings.Join(st.Aliases, " ")
			}
			if st.Error != "" {
				line += " — " + st.Error
			}
			lines = append(lines, line)
		}
		return lines
	}
	return []string{"[lua] usage: #lua reload | #lua status"}
}

// warnShadowedAliases reports script aliases a VM alias of the same name
// hides (VM aliases run first).
func (s *Session) warnShadowedAliases(engine *luascript.Engine) {
	if s.vm == nil {
		return
	}
	vmAliases := map[string]bool{}
	for _, a := range s.vm.Aliases() {
		if a.Enabled {
			vmAliases[a.Name] = true
		}
	}
	for _, st := range engine.Status() {
		for _, name := range st.Aliases {
			if vmAliases[name] {
				s.luaRefuse(st.Name, "", fmt.Sprintf("alias %q is hidden by a VM alias with the same name (VM aliases run first)", name))
			}
		}
	}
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

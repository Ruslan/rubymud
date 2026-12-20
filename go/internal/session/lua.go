package session

import (
	"encoding/json"
	"log"
	"os"

	"rubymud/go/internal/luascript"
	"rubymud/go/internal/vm"
)

// startLua loads the prototype Lua scripts from MUDHOST_LUA_DIR, if set.
func (s *Session) startLua() {
	dir := os.Getenv("MUDHOST_LUA_DIR")
	if dir == "" {
		return
	}
	engine, out, err := luascript.Load(dir,
		func(frame []byte) {
			s.broadcastMsg(ServerMsg{Type: "script_panels", Panels: json.RawMessage(frame)})
		},
		func(out luascript.Output) { s.applyLuaOutput(out) },
	)
	if err != nil {
		log.Printf("lua: %v", err)
		return
	}
	s.lua = engine
	s.applyLuaOutput(out)
}

// applyLuaOutput sends what a handler outside a MUD line asked for.
func (s *Session) applyLuaOutput(out luascript.Output) {
	for _, text := range out.Echoes {
		s.BroadcastResult(vm.Result{Text: text, Kind: vm.ResultEcho})
	}
	for _, cmd := range out.Commands {
		select {
		case s.cmdQueue <- cmdItem{line: cmd, source: "lua"}:
		default:
			log.Printf("lua: command queue full, dropped %q", cmd)
		}
	}
}

// ScriptPanelsFrame is the last Lua panel frame, replayed to a browser that
// attaches after it was sent.
func (s *Session) ScriptPanelsFrame() (ServerMsg, bool) {
	if s.lua == nil {
		return ServerMsg{}, false
	}
	frame := s.lua.Frame()
	if frame == nil {
		return ServerMsg{}, false
	}
	return ServerMsg{Type: "script_panels", Panels: json.RawMessage(frame)}, true
}

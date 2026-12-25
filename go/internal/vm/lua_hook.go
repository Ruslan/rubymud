package vm

import (
	"fmt"
	"strings"

	"rubymud/go/internal/storage"
)

// ResultLua is a #lua client command (reload, status): the session runs it,
// it never reaches the MUD.
const ResultLua ResultKind = "lua"

// LuaAliasResult is what script aliases asked for, for the VM to apply in
// place of the typed statement.
type LuaAliasResult struct {
	// Commands are evaluated like typed input one level deeper (aliases,
	// $vars, ; lists, # commands), so the expansion depth limit also bounds
	// Lua alias -> send -> alias recursion.
	Commands []string
	// Echoes are local lines (with handled false: what dry aliases would
	// have done; the statement then goes on as if they did not exist).
	Echoes []string
	// Vars are #var writes; Protected limits them like an agent's line.
	Vars      [][2]string
	Protected func(string) bool
}

// LuaAliases is the session's Lua engine as the VM sees it. Both methods are
// called with the VM lock held; they must not call back into the VM except
// through the preview function they are given.
type LuaAliases interface {
	HasLuaAlias(name string) bool
	// RunLuaAlias runs the script aliases called name. handled: a live
	// alias took the statement.
	RunLuaAlias(name string, args []string, line string, preview func(string) []string) (res LuaAliasResult, handled bool)
}

// SetLuaAliases installs (or, with nil, removes) the Lua alias hook. A Lua
// alias runs when no enabled VM alias of that name exists: VM aliases first.
func (v *VM) SetLuaAliases(h LuaAliases) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.luaAliases = h
}

// runLuaAlias runs the script aliases for a statement. handled: a live alias
// replaced it (results are its effects); otherwise results are only the
// local lines of dry aliases. Caller holds mu.
func (v *VM) runLuaAlias(cmd string, args []string, stmt string, depth int) ([]Result, bool) {
	if v.luaAliases == nil {
		return nil, false
	}
	if v.previewing {
		if v.luaAliases.HasLuaAlias(cmd) {
			return []Result{{Text: stmt + " (Lua alias, not run in a preview)", Kind: ResultEcho, Depth: depth}}, true
		}
		return nil, false
	}
	res, handled := v.luaAliases.RunLuaAlias(cmd, args, stmt, v.previewLocked)
	var out []Result
	for _, e := range res.Echoes {
		out = append(out, Result{Text: e, Kind: ResultEcho, TargetBuffer: "main", Depth: depth})
	}
	if !handled {
		return out, false
	}
	for _, kv := range res.Vars {
		name := strings.TrimSpace(kv[0])
		if err := storage.ValidateVariableName(name); err != nil {
			out = append(out, errorResults([]string{fmt.Sprintf("setVar %q: invalid name", name)}, depth)...)
			continue
		}
		if res.Protected != nil && res.Protected(name) {
			out = append(out, errorResults([]string{fmt.Sprintf("setVar {%s}: not changed — a death trap's safety condition reads this variable, and only the player may change it", name)}, depth)...)
			continue
		}
		if err := v.storeVariable(name, kv[1]); err != nil {
			out = append(out, errorResults([]string{fmt.Sprintf("setVar {%s}: %v", name, err)}, depth)...)
			continue
		}
		// shown like a #var inside an alias: not on the input line
		out = append(out, Result{Text: fmt.Sprintf("#variable {%s} = {%s}", name, kv[1]), Kind: ResultEcho, IsInternal: true, Depth: depth + 1, VariablesChanged: true})
	}
	if len(res.Commands) > 0 {
		saved := v.protectedVar
		if saved == nil && res.Protected != nil {
			v.protectedVar = res.Protected
		}
		for _, c := range res.Commands {
			out = append(out, v.evalLine(c, depth+1, nil)...)
		}
		v.protectedVar = saved
	}
	if out == nil {
		out = []Result{}
	}
	return out, true
}

// PreviewInput expands a line the way typed input is expanded (aliases,
// $vars, ; lists, speedwalk) without running anything: # client commands and
// Lua aliases are listed as not run. Dry-mode Lua scripts show it.
func (v *VM) PreviewInput(input string) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ensureFresh()
	return v.previewLocked(input)
}

func (v *VM) previewLocked(input string) []string {
	was := v.previewing
	v.previewing = true
	defer func() { v.previewing = was }()
	var out []string
	for _, r := range v.evalLine(input, 0, nil) {
		switch r.Kind {
		case ResultCommand, ResultEcho:
			if r.Text != "" {
				out = append(out, r.Text)
			}
		default:
			out = append(out, fmt.Sprintf("%s %s (not run in a preview)", r.Kind, r.Text))
		}
	}
	return out
}

func cmdLua(rest string, depth int) []Result {
	return []Result{{Text: strings.TrimSpace(rest), Kind: ResultLua, TargetBuffer: "main", Depth: depth}}
}

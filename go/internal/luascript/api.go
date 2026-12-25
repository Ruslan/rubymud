package luascript

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	lua "github.com/yuin/gopher-lua"
)

// MaxLuaString is the longest string a script can make: ".." refuses longer
// results (patched gopher-lua, see go/third_party/gopher-lua), and every
// library function that builds strings is capped lower (MaxStringResult).
// So one instruction never allocates more than a few times this.
const MaxLuaString = 16 << 20

// MaxHandlers caps a script's triggers, aliases and watchers each;
// MaxPanels its panels.
const (
	MaxHandlers = 256
	MaxPanels   = 64
)

// MaxCommandLength caps one send() command and one setVar() value.
const MaxCommandLength = 4096

// removedGlobals are the base-library functions a script must not have: file
// and module loading, chunk loading from strings (bytecode included),
// environment tricks, the collector and gopher-lua's debug printer.
var removedGlobals = []string{
	"dofile", "loadfile", "load", "loadstring", "require", "module",
	"getfenv", "setfenv", "collectgarbage", "_printregs", "newproxy",
}

// newSandbox makes a Lua state with only base, table, string, math and a
// clock-only os (time, clock, date, difftime on the engine clock), then the
// script API. No io, os.execute/remove/rename/exit/getenv, package/require,
// debug or coroutine (a coroutine would escape the per-call time budget).
func newSandbox(e *Engine, sc *script) *lua.LState {
	L := lua.NewState(lua.Options{SkipOpenLibs: true, CallStackSize: 200, RegistrySize: 1024 * 4, RegistryMaxSize: 1024 * 256, RegistryGrowStep: 1024,
		MaxStringLength: MaxLuaString})
	for _, lib := range []struct {
		name string
		fn   lua.LGFunction
	}{
		{lua.BaseLibName, lua.OpenBase},
		{lua.TabLibName, lua.OpenTable},
		{lua.StringLibName, lua.OpenString},
		{lua.MathLibName, lua.OpenMath},
		{lua.OsLibName, lua.OpenOs},
	} {
		L.Push(L.NewFunction(lib.fn))
		L.Push(lua.LString(lib.name))
		L.Call(1, 0)
	}
	for _, name := range removedGlobals {
		L.SetGlobal(name, lua.LNil)
	}
	installClockOS(e, L)
	installBoundedStringLib(L)
	installAPI(e, sc, L)
	for name, fn := range e.opts.testGlobals {
		L.SetGlobal(name, L.NewFunction(fn))
	}
	return L
}

func installClockOS(e *Engine, L *lua.LState) {
	orig := L.GetGlobal("os").(*lua.LTable)
	origTime := orig.RawGetString("time").(*lua.LFunction)
	origDate := orig.RawGetString("date").(*lua.LFunction)
	osT := L.NewTable()
	osT.RawSetString("difftime", orig.RawGetString("difftime"))
	osT.RawSetString("time", L.NewFunction(func(L *lua.LState) int {
		if _, ok := L.Get(1).(*lua.LTable); ok {
			// os.time{year=...}: the stock conversion of a date table
			L.Push(origTime)
			L.Push(L.Get(1))
			L.Call(1, 1)
			return 1
		}
		L.Push(lua.LNumber(e.clock.Now().Unix()))
		return 1
	}))
	osT.RawSetString("clock", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LNumber(e.clock.Now().Sub(e.start).Seconds()))
		return 1
	}))
	osT.RawSetString("date", L.NewFunction(func(L *lua.LState) int {
		format := L.OptString(1, "%c")
		if len(format) > 1024 {
			// a strftime directive expands to up to ~25 bytes
			L.RaiseError("os.date: the format is longer than 1024 bytes")
		}
		t := float64(L.OptNumber(2, lua.LNumber(e.clock.Now().Unix())))
		L.Push(origDate)
		L.Push(lua.LString(format))
		L.Push(lua.LNumber(t))
		L.Call(2, 1)
		return 1
	}))
	L.SetGlobal("os", osT)
}

// installAPI defines the script globals (see API.md):
//
//	createTrigger(p, fn)    p is a %N pattern or /regexp/; fn(v) with v[1].. and v:getParameter(n)
//	createAlias(name, fn)   fn(args) when the player types "name args..."
//	send(cmd) echo(text) print(...) gag()
//	after(sec, fn [, id]) cancel(id) now()
//	getVar(name) setVar(name, value)
//	state{...} store("name") watch(select, fn) panel(name, render)
//	text/bar/badge/button/stat cells, grid/flex/lines blocks
func installAPI(e *Engine, sc *script, L *lua.LState) {
	paramMeta := L.NewTable()
	paramIdx := L.NewTable()
	paramIdx.RawSetString("getParameter", L.NewFunction(func(L *lua.LState) int {
		t := L.CheckTable(1)
		L.Push(t.RawGetInt(L.CheckInt(2)))
		return 1
	}))
	paramMeta.RawSetString("__index", paramIdx)
	sc.paramMeta = paramMeta

	// API functions run on the worker during a call. They write only the
	// script's worker-owned fields and the call's callCtx (never engine
	// state, see worker.go); an abandoned script's calls fail.
	set := func(name string, fn lua.LGFunction) {
		L.SetGlobal(name, L.NewFunction(func(L *lua.LState) int {
			if sc.cur == nil || sc.abandoned.Load() {
				L.RaiseError("%v", errAbandoned)
			}
			return fn(L)
		}))
	}
	emit := func(kind Kind, text string, silent bool) {
		e.addTo(&sc.cur.out, sc.cur.cause, sc, kind, text, silent)
	}
	fail := func(format string, args ...any) {
		e.errorTo(&sc.cur.out, sc.cur.cause, sc, format, args...)
	}

	set("state", func(L *lua.LState) int {
		if t, ok := L.Get(1).(*lua.LTable); ok {
			L.Push(t)
		} else {
			L.Push(L.NewTable())
		}
		return 1
	})
	set("store", func(L *lua.LState) int {
		name := L.CheckString(1)
		t, ok := sc.stores[name]
		if !ok {
			t = L.NewTable()
			sc.stores[name] = t
		}
		L.Push(t)
		return 1
	})
	set("createTrigger", func(L *lua.LState) int {
		pattern := L.CheckString(1)
		fn := L.CheckFunction(2)
		re, err := tortillaPattern(pattern)
		if err != nil {
			L.RaiseError("createTrigger %q: %v", pattern, err)
		}
		if len(sc.triggers) >= MaxHandlers {
			L.RaiseError("createTrigger: a script may have at most %d triggers", MaxHandlers)
		}
		sc.triggers = append(sc.triggers, trigger{re: re, fn: fn})
		return 0
	})
	set("createAlias", func(L *lua.LState) int {
		name := L.CheckString(1)
		fn := L.CheckFunction(2)
		if name == "" || strings.HasPrefix(name, "#") || strings.IndexFunc(name, unicode.IsSpace) >= 0 || strings.ContainsAny(name, ";{}") {
			L.RaiseError("createAlias %q: the name must be one word, not starting with #", name)
		}
		for i, a := range sc.aliases {
			if a.name == name {
				sc.aliases[i].fn = fn
				return 0
			}
		}
		if len(sc.aliases) >= MaxHandlers {
			L.RaiseError("createAlias: a script may have at most %d aliases", MaxHandlers)
		}
		sc.aliases = append(sc.aliases, alias{name: name, fn: fn})
		sc.aliasesChanged = true
		return 0
	})
	set("send", func(L *lua.LState) int {
		text := L.CheckString(1)
		for _, cmd := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
			if len(cmd) > MaxCommandLength {
				fail("send: a command longer than %d bytes was dropped", MaxCommandLength)
				continue
			}
			if !sc.cmds.take(e.clock.Now()) {
				fail("rate limit: send(%q) dropped (at most %g commands/s, burst %d)", cmd, e.opts.CommandRate, e.opts.CommandBurst)
				continue
			}
			if sc.src.Mode == ModeDry {
				sc.stats.DryCommands++
				emit(KindDryCommand, cmd, false)
			} else {
				sc.stats.Commands++
				emit(KindCommand, cmd, false)
			}
		}
		return 0
	})
	echo := func(text string) {
		if !sc.echoes.take(e.clock.Now()) {
			sc.stats.Errors++
			emit(KindError, "rate limit: echo dropped", true)
			return
		}
		sc.stats.Echoes++
		emit(KindEcho, text, false)
	}
	set("echo", func(L *lua.LState) int {
		echo(lua.LVAsString(L.CheckAny(1)))
		return 0
	})
	set("print", func(L *lua.LState) int {
		// __tostring runs Lua here: on the worker, under the call's budget
		parts := make([]string, L.GetTop())
		size := 0
		for i := range parts {
			parts[i] = L.ToStringMeta(L.Get(i + 1)).String()
			if size += len(parts[i]); size > MaxStringResult {
				L.RaiseError("print: text longer than %d bytes", MaxStringResult)
			}
		}
		echo(strings.Join(parts, "\t"))
		return 0
	})
	set("gag", func(L *lua.LState) int {
		if !sc.cur.inLine {
			L.RaiseError("gag() works only in a trigger handler (or a watch it caused)")
		}
		sc.stats.Gags++
		if sc.src.Mode == ModeDry {
			emit(KindGag, "dry: the line is not hidden", false)
			return 0
		}
		if c := sc.cur; !c.gagged && !c.out.Gag {
			c.out.Gag = true
			emit(KindGag, "line hidden", false)
		}
		return 0
	})
	set("now", func(L *lua.LState) int {
		L.Push(lua.LNumber(float64(e.clock.Now().UnixNano()) / 1e9))
		return 1
	})
	set("after", func(L *lua.LState) int {
		sec := float64(L.CheckNumber(1))
		fn := L.CheckFunction(2)
		if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 || sec > 7*24*3600 {
			L.RaiseError("after(%v): seconds must be between 0 and one week", sec)
		}
		var id string
		ret := L.Get(3)
		switch v := ret.(type) {
		case lua.LString:
			id = "s:" + string(v)
		case lua.LNumber:
			id = "n:" + strconv.FormatFloat(float64(v), 'g', -1, 64)
		case *lua.LNilType:
			for {
				sc.autoID++
				id = "n:" + strconv.Itoa(sc.autoID)
				if _, used := sc.timers[id]; !used {
					break
				}
			}
			ret = lua.LNumber(sc.autoID)
		default:
			L.RaiseError("after: the id must be a string or a number")
		}
		if _, replacing := sc.timers[id]; !replacing && len(sc.timers) >= e.opts.MaxTimers {
			L.RaiseError("after: too many pending timers (%d)", e.opts.MaxTimers)
		}
		sc.timers[id] = &luaTimer{id: id, ret: ret, due: e.clock.Now().Add(time.Duration(sec * float64(time.Second))), seq: e.timerSeq.Add(1), fn: fn}
		L.Push(ret)
		return 1
	})
	set("cancel", func(L *lua.LState) int {
		var id string
		switch v := L.Get(1).(type) {
		case lua.LString:
			id = "s:" + string(v)
		case lua.LNumber:
			id = "n:" + strconv.FormatFloat(float64(v), 'g', -1, 64)
		}
		_, ok := sc.timers[id]
		delete(sc.timers, id)
		L.Push(lua.LBool(ok))
		return 1
	})
	set("getVar", func(L *lua.LState) int {
		name := L.CheckString(1)
		c := sc.cur
		if sc.dryBatch == c.batch {
			if v, ok := sc.dryVars[name]; ok {
				L.Push(lua.LString(v))
				return 1
			}
		}
		if v, ok := c.own[name]; ok {
			L.Push(lua.LString(v))
			return 1
		}
		if v, ok := c.vars[name]; ok {
			L.Push(lua.LString(v))
			return 1
		}
		if e.opts.GetVar != nil {
			if v, ok := e.opts.GetVar(name); ok {
				L.Push(lua.LString(v))
				return 1
			}
		}
		L.Push(lua.LNil)
		return 1
	})
	set("setVar", func(L *lua.LState) int {
		name := L.CheckString(1)
		val := L.CheckAny(2)
		if name == "" || strings.ContainsAny(name, " \t{}$;") {
			L.RaiseError("setVar %q: invalid variable name", name)
		}
		if val == lua.LNil {
			L.RaiseError("setVar %q: the value must not be nil", name)
		}
		value := lua.LVAsString(val)
		if len(value) > MaxCommandLength {
			L.RaiseError("setVar %q: the value is longer than %d bytes", name, MaxCommandLength)
		}
		c := sc.cur
		if sc.src.Mode == ModeDry {
			// Visible to this script only, for this handler run: a dry
			// write must never reach live scripts or the VM.
			if sc.dryBatch != c.batch {
				sc.dryVars, sc.dryBatch = map[string]string{}, c.batch
			}
			sc.dryVars[name] = value
			sc.stats.DryCommands++
			emit(KindDryCommand, fmt.Sprintf("setVar(%s, %s)", name, value), false)
			return 0
		}
		if c.own == nil {
			c.own = map[string]string{}
		}
		c.own[name] = value
		c.out.Vars = append(c.out.Vars, VarSet{Script: sc.src.label(), Name: name, Value: value})
		emit(KindVar, name+" = "+value, false)
		return 0
	})
	set("watch", func(L *lua.LState) int {
		sel, fn := L.CheckFunction(1), L.CheckFunction(2)
		if len(sc.watchers) >= MaxHandlers {
			L.RaiseError("watch: a script may have at most %d watchers", MaxHandlers)
		}
		sc.watchers = append(sc.watchers, &watcher{sel: sel, fn: fn})
		return 0
	})
	set("panel", func(L *lua.LState) int {
		name, render := L.CheckString(1), L.CheckFunction(2)
		sc.panelsDirty = true
		for i := range sc.panels {
			if sc.panels[i].name == name { // the same name replaces the panel
				sc.panels[i].render = render
				return 0
			}
		}
		if len(sc.panels) >= MaxPanels {
			L.RaiseError("panel: a script may have at most %d panels", MaxPanels)
		}
		sc.panels = append(sc.panels, panelDef{name: name, render: render})
		return 0
	})

	cell := func(kind string, fill func(L *lua.LState, t *lua.LTable)) lua.LGFunction {
		return func(L *lua.LState) int {
			t := L.NewTable()
			t.RawSetString("t", lua.LString(kind))
			fill(L, t)
			L.Push(t)
			return 1
		}
	}
	optString := func(L *lua.LState, t *lua.LTable, key string, n int) {
		if v := L.Get(n); v != lua.LNil {
			t.RawSetString(key, lua.LString(lua.LVAsString(v)))
		}
	}
	set("text", cell("text", func(L *lua.LState, t *lua.LTable) {
		t.RawSetString("v", lua.LString(lua.LVAsString(L.Get(1))))
		optString(L, t, "level", 2)
	}))
	set("bar", cell("bar", func(L *lua.LState, t *lua.LTable) {
		v, max := float64(L.CheckNumber(1)), float64(L.OptNumber(2, 100))
		t.RawSetString("v", lua.LNumber(v))
		t.RawSetString("max", lua.LNumber(max))
		level := L.OptString(3, "")
		if level == "" {
			ratio := 0.0
			if max > 0 {
				ratio = v / max
			}
			switch {
			case ratio > 0.6:
				level = "good"
			case ratio > 0.3:
				level = "warn"
			default:
				level = "bad"
			}
		}
		t.RawSetString("level", lua.LString(level))
		optString(L, t, "label", 4)
	}))
	set("badge", cell("badge", func(L *lua.LState, t *lua.LTable) {
		t.RawSetString("v", lua.LString(L.CheckString(1)))
		optString(L, t, "level", 2)
	}))
	set("button", cell("button", func(L *lua.LState, t *lua.LTable) {
		t.RawSetString("v", lua.LString(L.CheckString(1)))
		t.RawSetString("cmd", lua.LString(L.CheckString(2)))
		optString(L, t, "level", 3)
	}))
	set("stat", cell("stat", func(L *lua.LState, t *lua.LTable) {
		t.RawSetString("v", lua.LString(lua.LVAsString(L.Get(1))))
		optString(L, t, "label", 2)
		optString(L, t, "level", 3)
	}))

	block := func(kind string, keys ...string) lua.LGFunction {
		return func(L *lua.LState) int {
			src := L.CheckTable(1)
			t := L.NewTable()
			t.RawSetString("block", lua.LString(kind))
			for _, k := range keys {
				if v := src.RawGetString(k); v != lua.LNil {
					t.RawSetString(k, v)
				}
			}
			items := L.NewTable()
			for i := 1; i <= src.Len(); i++ {
				items.Append(src.RawGetInt(i))
			}
			if items.Len() > 0 {
				t.RawSetString("items", items)
			}
			L.Push(t)
			return 1
		}
	}
	set("grid", block("grid", "title", "columns", "rows"))
	set("flex", block("flex", "title"))
	set("lines", block("lines", "title"))
}

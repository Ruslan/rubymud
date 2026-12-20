package luascript

import (
	lua "github.com/yuin/gopher-lua"
)

// installAPI defines the script globals of the prototype:
//
//	state{...}              temporary table (lives until the scripts reload)
//	store("name")           named table; in-memory in the prototype
//	createTrigger(p, fn)    p is a %N pattern or /regexp/; fn(v) with v[1].. and v:getParameter(n)
//	send(cmd)               send a command to the MUD
//	echo(text)              print a local line (ANSI allowed)
//	watch(select, fn)       fn(new, old) after a handler when select() changed
//	panel(name, render)     render() returns blocks: grid{}, flex{}, lines{}
//	text/bar/badge/button/stat   panel cells; bar(value, max, level?, label?)
func (e *Engine) installAPI() {
	L := e.L
	paramMeta := L.NewTable()
	paramIdx := L.NewTable()
	paramIdx.RawSetString("getParameter", L.NewFunction(func(L *lua.LState) int {
		t := L.CheckTable(1)
		L.Push(t.RawGetInt(L.CheckInt(2)))
		return 1
	}))
	paramMeta.RawSetString("__index", paramIdx)
	e.L.SetGlobal("__paramMeta", paramMeta)

	set := func(name string, fn lua.LGFunction) { L.SetGlobal(name, L.NewFunction(fn)) }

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
		t, ok := e.stores[name]
		if !ok {
			t = L.NewTable()
			e.stores[name] = t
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
		e.triggers = append(e.triggers, trigger{script: e.current, re: re, fn: fn})
		return 0
	})
	set("send", func(L *lua.LState) int {
		e.out.Commands = append(e.out.Commands, L.CheckString(1))
		return 0
	})
	set("echo", func(L *lua.LState) int {
		e.out.Echoes = append(e.out.Echoes, L.CheckString(1))
		return 0
	})
	set("watch", func(L *lua.LState) int {
		e.watchers = append(e.watchers, &watcher{sel: L.CheckFunction(1), fn: L.CheckFunction(2)})
		return 0
	})
	set("panel", func(L *lua.LState) int {
		e.panels = append(e.panels, panelDef{name: L.CheckString(1), render: L.CheckFunction(2)})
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

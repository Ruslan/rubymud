package luascript

import (
	"fmt"
	"strconv"
	"strings"

	lua "github.com/yuin/gopher-lua"

	"rubymud/go/internal/luascript/lpm"
)

// Resource-bounded replacements for parts of the string and table libraries.
// The stock functions run in Go, out of reach of the per-call time limit: a
// backtracking pattern could run for hours and string.rep could allocate
// gigabytes. These keep the Lua 5.1 behaviour but stop on the call's context,
// bound the matcher's steps and refuse results over MaxStringResult.

const (
	// MaxStringResult caps a string built by string.rep, string.gsub,
	// string.format and table.concat.
	MaxStringResult = 1 << 20
	// maxPatternSteps bounds one pattern search (find, match, gmatch, gsub).
	maxPatternSteps = 20_000_000
)

func installBoundedStringLib(L *lua.LState) {
	strT := L.GetGlobal("string").(*lua.LTable)
	origFormat := strT.RawGetString("format").(*lua.LFunction)
	set := func(name string, fn lua.LGFunction) { strT.RawSetString(name, L.NewFunction(fn)) }
	set("find", strFind)
	set("match", strMatch)
	set("gmatch", strGmatch)
	set("gsub", strGsub)
	set("rep", strRep)
	set("format", func(L *lua.LState) int {
		if err := checkFormatWidths(L.CheckString(1)); err != nil {
			L.RaiseError("%v", err)
		}
		top := L.GetTop()
		L.Push(origFormat)
		for i := 1; i <= top; i++ {
			L.Push(L.Get(i))
		}
		L.Call(top, 1)
		if s := L.Get(-1); len(lua.LVAsString(s)) > MaxStringResult {
			L.RaiseError("string.format: result longer than %d bytes", MaxStringResult)
		}
		return 1
	})
	tabT := L.GetGlobal("table").(*lua.LTable)
	origConcat := tabT.RawGetString("concat").(*lua.LFunction)
	tabT.RawSetString("concat", L.NewFunction(func(L *lua.LState) int {
		t := L.CheckTable(1)
		sep := L.OptString(2, "")
		i := L.OptInt(3, 1)
		j := L.OptInt(4, t.Len())
		total := 0
		for k := i; k <= j; k++ {
			total += len(lua.LVAsString(t.RawGetInt(k))) + len(sep)
			if total > MaxStringResult {
				L.RaiseError("table.concat: result longer than %d bytes", MaxStringResult)
			}
		}
		top := L.GetTop()
		L.Push(origConcat)
		for k := 1; k <= top; k++ {
			L.Push(L.Get(k))
		}
		L.Call(top, 1)
		return 1
	}))
}

// checkFormatWidths refuses widths and precisions over two digits, as Lua 5.1
// does ("%99999999d" would allocate a huge string).
func checkFormatWidths(f string) error {
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			continue
		}
		i++
		if i < len(f) && f[i] == '%' {
			continue
		}
		for i < len(f) && strings.IndexByte("-+ #0", f[i]) >= 0 {
			i++
		}
		n := 0
		for i < len(f) && f[i] >= '0' && f[i] <= '9' {
			i++
			n++
		}
		if i < len(f) && f[i] == '.' {
			i++
			p := 0
			for i < len(f) && f[i] >= '0' && f[i] <= '9' {
				i++
				p++
			}
			if p > 2 {
				n = 3
			}
		}
		if n > 2 {
			return fmt.Errorf("invalid format (width or precision too long)")
		}
	}
	return nil
}

// find runs the bounded matcher with the call's context as its stop.
func find(L *lua.LState, pattern, str string, offset, limit int) []*lpm.MatchData {
	ctx := L.Context()
	var stop func() bool
	if ctx != nil {
		stop = func() bool { return ctx.Err() != nil }
	}
	mds, err := lpm.Find(pattern, []byte(str), offset, limit, maxPatternSteps, stop)
	if err != nil {
		L.RaiseError("%s", err.Error())
	}
	return mds
}

func strIndex(str string, i int, start bool) int {
	if start && i != 0 {
		i--
	}
	l := len(str)
	if i < 0 {
		i = l + i + 1
	}
	if i < 0 {
		i = 0
	}
	if !start && i > l {
		i = l
	}
	return i
}

func pushCaptures(L *lua.LState, md *lpm.MatchData, str string, wholeIfNone bool) int {
	if md.CaptureLength() == 2 {
		if !wholeIfNone {
			return 0
		}
		L.Push(lua.LString(str[md.Capture(0):md.Capture(1)]))
		return 1
	}
	n := 0
	for i := 2; i < md.CaptureLength(); i += 2 {
		if md.IsPosCapture(i) {
			L.Push(lua.LNumber(md.Capture(i)))
		} else {
			L.Push(lua.LString(str[md.Capture(i):md.Capture(i+1)]))
		}
		n++
	}
	return n
}

func strFind(L *lua.LState) int {
	str := L.CheckString(1)
	pattern := L.CheckString(2)
	if len(pattern) == 0 {
		L.Push(lua.LNumber(1))
		L.Push(lua.LNumber(0))
		return 2
	}
	init := strIndex(str, L.OptInt(3, 1), true)
	if init > len(str) {
		L.Push(lua.LNil)
		return 1
	}
	if L.GetTop() >= 4 && lua.LVAsBool(L.Get(4)) {
		pos := strings.Index(str[init:], pattern)
		if pos < 0 {
			L.Push(lua.LNil)
			return 1
		}
		L.Push(lua.LNumber(init + pos + 1))
		L.Push(lua.LNumber(init + pos + len(pattern)))
		return 2
	}
	mds := find(L, pattern, str, init, 1)
	if len(mds) == 0 {
		L.Push(lua.LNil)
		return 1
	}
	md := mds[0]
	L.Push(lua.LNumber(md.Capture(0) + 1))
	L.Push(lua.LNumber(md.Capture(1)))
	return 2 + pushCaptures(L, md, str, false)
}

func strMatch(L *lua.LState) int {
	str := L.CheckString(1)
	pattern := L.CheckString(2)
	offset := L.OptInt(3, 1)
	if offset < 0 {
		offset = len(str) + offset + 1
	}
	offset--
	if offset < 0 {
		offset = 0
	}
	if offset > len(str) {
		L.Push(lua.LNil)
		return 1
	}
	mds := find(L, pattern, str, offset, 1)
	if len(mds) == 0 {
		L.Push(lua.LNil)
		return 1
	}
	return pushCaptures(L, mds[0], str, true)
}

func strGmatch(L *lua.LState) int {
	str := L.CheckString(1)
	pattern := L.CheckString(2)
	mds := find(L, pattern, str, 0, -1)
	pos := 0
	L.Push(L.NewFunction(func(L *lua.LState) int {
		if pos >= len(mds) {
			return 0
		}
		md := mds[pos]
		pos++
		return pushCaptures(L, md, str, true)
	}))
	return 1
}

func captured(L *lua.LState, md *lpm.MatchData, str string, idx int) string {
	if idx >= md.CaptureLength() {
		if idx == 2 { // %1 without captures is the whole match
			idx = 0
		} else {
			L.RaiseError("invalid capture index")
		}
	}
	if md.IsPosCapture(idx) {
		return strconv.Itoa(md.Capture(idx))
	}
	return str[md.Capture(idx):md.Capture(idx+1)]
}

func strGsub(L *lua.LState) int {
	str := L.CheckString(1)
	pat := L.CheckString(2)
	L.CheckTypes(3, lua.LTString, lua.LTNumber, lua.LTTable, lua.LTFunction)
	repl := L.Get(3)
	limit := L.OptInt(4, -1)
	mds := find(L, pat, str, 0, limit)
	var b strings.Builder
	last := 0
	grow := func(s string) {
		if b.Len()+len(s) > MaxStringResult {
			L.RaiseError("string.gsub: result longer than %d bytes", MaxStringResult)
		}
		b.WriteString(s)
	}
	for _, md := range mds {
		start, end := md.Capture(0), md.Capture(1)
		grow(str[last:start])
		whole := str[start:end]
		var out string
		keep := true
		switch r := repl.(type) {
		case lua.LString, lua.LNumber:
			rs := lua.LVAsString(r)
			var rb strings.Builder
			for i := 0; i < len(rs); i++ {
				c := rs[i]
				if c == '%' && i+1 < len(rs) {
					i++
					if d := rs[i]; d >= '0' && d <= '9' {
						if d == '0' {
							rb.WriteString(whole)
						} else {
							rb.WriteString(captured(L, md, str, 2*int(d-'0')))
						}
					} else {
						rb.WriteByte(d)
					}
					continue
				}
				rb.WriteByte(c)
				if rb.Len() > MaxStringResult {
					L.RaiseError("string.gsub: result longer than %d bytes", MaxStringResult)
				}
			}
			out = rb.String()
		case *lua.LTable:
			key := captured(L, md, str, 2)
			var v lua.LValue
			if md.CaptureLength() > 2 && md.IsPosCapture(2) {
				v = L.GetTable(r, lua.LNumber(md.Capture(2)))
			} else {
				v = L.GetField(r, key)
			}
			if lua.LVIsFalse(v) {
				keep = false
			} else {
				out = lua.LVAsString(v)
			}
		case *lua.LFunction:
			L.Push(r)
			n := 0
			if md.CaptureLength() > 2 {
				for i := 2; i < md.CaptureLength(); i += 2 {
					if md.IsPosCapture(i) {
						L.Push(lua.LNumber(md.Capture(i)))
					} else {
						L.Push(lua.LString(str[md.Capture(i):md.Capture(i+1)]))
					}
					n++
				}
			} else {
				L.Push(lua.LString(whole))
				n = 1
			}
			L.Call(n, 1)
			v := L.Get(-1)
			L.Pop(1)
			if lua.LVIsFalse(v) {
				keep = false
			} else {
				out = lua.LVAsString(v)
			}
		}
		if keep {
			grow(out)
		} else {
			grow(whole)
		}
		last = end
	}
	grow(str[last:])
	L.Push(lua.LString(b.String()))
	L.Push(lua.LNumber(len(mds)))
	return 2
}

func strRep(L *lua.LState) int {
	str := L.CheckString(1)
	n := L.CheckInt(2)
	if n <= 0 || str == "" {
		L.Push(lua.LString(""))
		return 1
	}
	if n > MaxStringResult/len(str) {
		L.RaiseError("string.rep: result longer than %d bytes", MaxStringResult)
	}
	L.Push(lua.LString(strings.Repeat(str, n)))
	return 1
}

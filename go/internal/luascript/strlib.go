package luascript

import (
	"fmt"
	"sort"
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
		f := L.CheckString(1)
		size, err := formatSize(f, func(i int) lua.LValue { return L.Get(i + 1) }, L.GetTop()-1)
		if err != nil {
			L.RaiseError("%v", err)
		}
		if size > MaxStringResult {
			L.RaiseError("string.format: result longer than %d bytes", MaxStringResult)
		}
		top := L.GetTop()
		L.Push(origFormat)
		for i := 1; i <= top; i++ {
			L.Push(L.Get(i))
		}
		L.Call(top, 1)
		return 1
	})
	set("byte", strByte)
	tabT := L.GetGlobal("table").(*lua.LTable)
	tabT.RawSetString("concat", L.NewFunction(tabConcat))
	origSort := tabT.RawGetString("sort").(*lua.LFunction)
	tabT.RawSetString("sort", L.NewFunction(func(L *lua.LState) int {
		if L.GetTop() >= 2 && L.Get(2) != lua.LNil {
			// with a comparator every comparison is a Lua call, which
			// checks the call's context
			top := L.GetTop()
			L.Push(origSort)
			for i := 1; i <= top; i++ {
				L.Push(L.Get(i))
			}
			L.Call(top, 0)
			return 0
		}
		tabSort(L)
		return 0
	}))
	unpack := L.NewFunction(tabUnpack)
	L.SetGlobal("unpack", unpack)
	if tabT.RawGetString("unpack") != lua.LNil {
		tabT.RawSetString("unpack", unpack)
	}
}

// maxResults caps the values one call may return (unpack, string.byte), as
// Lua 5.1's C stack limit does: a huge range would grow the Lua stack for
// seconds before failing.
const maxResults = 8000

func tabConcat(L *lua.LState) int {
	t := L.CheckTable(1)
	sep := L.OptString(2, "")
	i := L.OptInt(3, 1)
	j := L.OptInt(4, t.Len())
	ctx := L.Context()
	var b strings.Builder
	for k := i; k <= j && k >= i; k++ {
		v := t.RawGetInt(k)
		switch v.(type) {
		case lua.LString, lua.LNumber:
		default:
			L.RaiseError("invalid value (at index %d) in table for 'concat'", k)
		}
		s := lua.LVAsString(v)
		if b.Len()+len(s)+len(sep) > MaxStringResult {
			L.RaiseError("table.concat: result longer than %d bytes", MaxStringResult)
		}
		b.WriteString(s)
		if k < j {
			b.WriteString(sep)
		}
		if k&4095 == 0 && ctx != nil && ctx.Err() != nil {
			L.RaiseError("%v", ctx.Err())
		}
	}
	L.Push(lua.LString(b.String()))
	return 1
}

// tabSort sorts t[1..#t] with Lua's < (metamethods included), checking the
// call's context: the stock sort without a comparator runs in Go throughout.
func tabSort(L *lua.LState) {
	t := L.CheckTable(1)
	n := t.Len()
	vals := make([]lua.LValue, n)
	for i := range vals {
		vals[i] = t.RawGetInt(i + 1)
	}
	ctx := L.Context()
	cmp := 0
	sort.Slice(vals, func(i, j int) bool {
		if cmp++; cmp&4095 == 0 && ctx != nil && ctx.Err() != nil {
			L.RaiseError("%v", ctx.Err())
		}
		return L.LessThan(vals[i], vals[j])
	})
	for i, v := range vals {
		t.RawSetInt(i+1, v)
	}
}

func tabUnpack(L *lua.LState) int {
	t := L.CheckTable(1)
	i := L.OptInt(2, 1)
	j := L.OptInt(3, t.Len())
	if i > j {
		return 0
	}
	n := j - i + 1
	if n <= 0 || n > maxResults {
		L.RaiseError("too many results to unpack")
	}
	for k := i; k <= j; k++ {
		L.Push(t.RawGetInt(k))
	}
	return n
}

func strByte(L *lua.LState) int {
	str := L.CheckString(1)
	l := len(str)
	rel := func(p int) int {
		if p < 0 {
			p = l + p + 1
		}
		return p
	}
	i := rel(L.OptInt(2, 1))
	j := rel(L.OptInt(3, i))
	if i < 1 {
		i = 1
	}
	if j > l {
		j = l
	}
	if i > j {
		return 0
	}
	n := j - i + 1
	if n > maxResults {
		L.RaiseError("string slice too long")
	}
	for k := i; k <= j; k++ {
		L.Push(lua.LNumber(str[k-1]))
	}
	return n
}

// formatSize bounds the length of string.format's result before it is built
// (the formatter is Go's fmt on the Lua values: Go verbs, and explicit
// argument indexes such as %[1]s that can repeat one big argument). Widths
// and precisions over two digits are refused, as Lua 5.1 does.
func formatSize(f string, arg func(i int) lua.LValue, nargs int) (int, error) {
	size := len(f)
	next := 1
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			continue
		}
		i++
		if i < len(f) && f[i] == '%' {
			continue
		}
		idx := 0
		digits := 0
		for i < len(f) && strings.IndexByte("-+ #0123456789.[]*", f[i]) >= 0 {
			switch c := f[i]; {
			case c == '0' && digits == 0:
				// the zero-padding flag, not a width digit
			case c >= '0' && c <= '9':
				digits++
				if digits > 2 {
					return 0, fmt.Errorf("invalid format (width or precision too long)")
				}
			case c == '[':
				j := strings.IndexByte(f[i:], ']')
				if j < 0 {
					return 0, fmt.Errorf("invalid format (unclosed [)")
				}
				n, err := strconv.Atoi(f[i+1 : i+j])
				if err != nil {
					return 0, fmt.Errorf("invalid format (bad argument index)")
				}
				idx = n
				i += j
				digits = 0
			default:
				digits = 0
			}
			i++
		}
		if i >= len(f) {
			break
		}
		if idx > 0 {
			next = idx
		}
		n := next
		next++
		size += 99 + 32 // width and a formatted number
		if n < 1 || n > nargs {
			continue
		}
		l := len(arg(n).String()) // what fmt prints for a Lua value; no Lua runs
		switch f[i] {
		case 'q':
			size += 10*l + 2
		case 'x', 'X':
			size += 2 * l
		default:
			size += l
		}
		if size > MaxStringResult {
			return size, nil
		}
	}
	return size, nil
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

// ctxStop is the matcher's stop function for the call running now (a
// gmatch iterator may be called in a later call than the one that made it).
func ctxStop(L *lua.LState) func() bool {
	ctx := L.Context()
	if ctx == nil {
		return nil
	}
	return func() bool { return ctx.Err() != nil }
}

func newMatcher(L *lua.LState, pattern, str string) *lpm.Matcher {
	m, err := lpm.NewMatcher(pattern, []byte(str), 0, maxPatternSteps)
	if err != nil {
		L.RaiseError("%s", err.Error())
	}
	return m
}

func nextMatch(L *lua.LState, m *lpm.Matcher) *lpm.MatchData {
	md, err := m.Next(ctxStop(L))
	if err != nil {
		L.RaiseError("%s", err.Error())
	}
	return md
}

func strGmatch(L *lua.LState) int {
	str := L.CheckString(1)
	pattern := L.CheckString(2)
	if strings.HasPrefix(pattern, "^") {
		// Lua 5.1's gmatch has no anchor: a leading ^ is a plain character
		pattern = "%" + pattern
	}
	m := newMatcher(L, pattern, str)
	L.Push(L.NewFunction(func(L *lua.LState) int {
		md := nextMatch(L, m)
		if md == nil {
			return 0
		}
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
	m := newMatcher(L, pat, str)
	var b strings.Builder
	// every write is checked first: a "%0%0%0..." replacement must not build
	// a huge string before the cap is noticed
	write := func(s string) {
		if b.Len()+len(s) > MaxStringResult {
			L.RaiseError("string.gsub: result longer than %d bytes", MaxStringResult)
		}
		b.WriteString(s)
	}
	last, n := 0, 0
	for limit < 0 || n < limit {
		md := nextMatch(L, m)
		if md == nil {
			break
		}
		n++
		start, end := md.Capture(0), md.Capture(1)
		write(str[last:start])
		whole := str[start:end]
		switch r := repl.(type) {
		case lua.LString, lua.LNumber:
			rs := lua.LVAsString(r)
			for i := 0; i < len(rs); i++ {
				c := rs[i]
				if c != '%' || i+1 == len(rs) {
					write(rs[i : i+1])
					continue
				}
				i++
				switch d := rs[i]; {
				case d == '0':
					write(whole)
				case d >= '1' && d <= '9':
					write(captured(L, md, str, 2*int(d-'0')))
				default:
					write(rs[i : i+1])
				}
			}
		case *lua.LTable:
			var v lua.LValue
			if md.CaptureLength() > 2 && md.IsPosCapture(2) {
				v = L.GetTable(r, lua.LNumber(md.Capture(2)))
			} else {
				v = L.GetField(r, captured(L, md, str, 2))
			}
			if lua.LVIsFalse(v) {
				write(whole)
			} else {
				write(gsubValue(L, v))
			}
		case *lua.LFunction:
			L.Push(r)
			k := 0
			if md.CaptureLength() > 2 {
				for i := 2; i < md.CaptureLength(); i += 2 {
					if md.IsPosCapture(i) {
						L.Push(lua.LNumber(md.Capture(i)))
					} else {
						L.Push(lua.LString(str[md.Capture(i):md.Capture(i+1)]))
					}
					k++
				}
			} else {
				L.Push(lua.LString(whole))
				k = 1
			}
			L.Call(k, 1)
			v := L.Get(-1)
			L.Pop(1)
			if lua.LVIsFalse(v) {
				write(whole)
			} else {
				write(gsubValue(L, v))
			}
		}
		last = end
	}
	write(str[last:])
	L.Push(lua.LString(b.String()))
	L.Push(lua.LNumber(n))
	return 2
}

// gsubValue is a table or function replacement: a string or a number.
func gsubValue(L *lua.LState, v lua.LValue) string {
	switch v.(type) {
	case lua.LString, lua.LNumber:
		return lua.LVAsString(v)
	}
	L.RaiseError("invalid replacement value (a %s)", v.Type().String())
	return ""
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

// Package luascript is the PROTOTYPE of Lua scripting (branch proto/lua, see
// docs/dev/planned/lua-reactive.md). One Engine per game session runs every
// *.lua file of a directory in one gopher-lua state. Scripts react to MUD
// lines, send commands, print local lines and describe panels; the host
// re-renders panels after handlers (at most every frameInterval) and ships a
// frame only when it changed. Nothing is persisted yet: store() is an
// in-memory table.
package luascript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	lua "github.com/yuin/gopher-lua"
)

const frameInterval = 100 * time.Millisecond

var trailingCapture = regexp.MustCompile(`%\d$`)

// Output is what one handler pass asks of the host.
type Output struct {
	Commands []string
	Echoes   []string
}

type trigger struct {
	script string
	re     *regexp.Regexp
	fn     *lua.LFunction
}

type watcher struct {
	sel, fn *lua.LFunction
	last    string
	primed  bool
}

type panelDef struct {
	name   string
	render *lua.LFunction
}

// Engine is one session's Lua state. Every call into Lua holds mu.
type Engine struct {
	mu       sync.Mutex
	L        *lua.LState
	triggers []trigger
	watchers []*watcher
	panels   []panelDef
	stores   map[string]*lua.LTable
	out      Output
	current  string // script being loaded, for messages

	frame       []byte // last frame sent (JSON)
	lastRender  time.Time
	renderTimer *time.Timer
	onFrame     func(frame []byte)
	onAsync     func(out Output)
	closed      bool
}

// Load runs every *.lua file in dir (sorted by name). A script that fails to
// load is reported in Output.Echoes and skipped; the others still run.
func Load(dir string, onFrame func([]byte), onAsync func(Output)) (*Engine, Output, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.lua"))
	if err != nil {
		return nil, Output{}, err
	}
	sort.Strings(files)
	e := &Engine{L: lua.NewState(lua.Options{SkipOpenLibs: false}), stores: map[string]*lua.LTable{}, onFrame: onFrame, onAsync: onAsync}
	e.installAPI()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, f := range files {
		e.current = filepath.Base(f)
		src, err := os.ReadFile(f)
		if err != nil {
			e.echoErr(err)
			continue
		}
		if err := e.L.DoString(string(src)); err != nil {
			e.echoErr(err)
			continue
		}
		e.out.Echoes = append(e.out.Echoes, fmt.Sprintf("\x1b[36m[lua] %s загружен\x1b[0m", e.current))
	}
	e.current = ""
	e.afterHandlersLocked(true)
	return e, e.takeOutput(), nil
}

// OnLine runs the triggers matching one plain MUD line.
func (e *Engine) OnLine(plain string) Output {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Output{}
	}
	fired := false
	for _, t := range e.triggers {
		m := t.re.FindStringSubmatch(plain)
		if m == nil {
			continue
		}
		fired = true
		args := e.L.NewTable()
		for i, g := range m {
			args.RawSetInt(i, lua.LString(g))
		}
		args.RawSetString("line", lua.LString(plain))
		e.L.SetMetatable(args, e.L.GetGlobal("__paramMeta"))
		e.call(t.fn, args)
	}
	if fired {
		e.afterHandlersLocked(false)
	}
	return e.takeOutput()
}

// Frame is the last panel frame, for a browser that attaches later.
func (e *Engine) Frame() []byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.frame
}

func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.closed = true
	if e.renderTimer != nil {
		e.renderTimer.Stop()
	}
	e.L.Close()
}

func (e *Engine) takeOutput() Output {
	o := e.out
	e.out = Output{}
	return o
}

func (e *Engine) echoErr(err error) {
	where := e.current
	if where == "" {
		where = "script"
	}
	e.out.Echoes = append(e.out.Echoes, fmt.Sprintf("\x1b[31m[lua] %s: %v\x1b[0m", where, err))
}

func (e *Engine) call(fn *lua.LFunction, args ...lua.LValue) []lua.LValue {
	top := e.L.GetTop()
	if err := e.L.CallByParam(lua.P{Fn: fn, NRet: lua.MultRet, Protect: true}, args...); err != nil {
		e.echoErr(err)
		e.L.SetTop(top)
		return nil
	}
	n := e.L.GetTop() - top
	res := make([]lua.LValue, n)
	for i := 0; i < n; i++ {
		res[i] = e.L.Get(top + 1 + i)
	}
	e.L.SetTop(top)
	return res
}

// afterHandlersLocked runs the watchers, then renders panels now or schedules
// one render at the end of the current frame interval.
func (e *Engine) afterHandlersLocked(force bool) {
	for _, w := range e.watchers {
		res := e.call(w.sel)
		var v lua.LValue = lua.LNil
		if len(res) > 0 {
			v = res[0]
		}
		key := snapshot(v)
		if !w.primed {
			w.primed, w.last = true, key
			continue
		}
		if key != w.last {
			old := w.last
			w.last = key
			e.call(w.fn, v, lua.LString(old))
		}
	}
	if len(e.panels) == 0 {
		return
	}
	since := time.Since(e.lastRender)
	if force || since >= frameInterval {
		e.renderLocked()
		return
	}
	if e.renderTimer == nil {
		e.renderTimer = time.AfterFunc(frameInterval-since, func() {
			e.mu.Lock()
			e.renderTimer = nil
			if !e.closed {
				e.renderLocked()
			}
			out := e.takeOutput()
			e.mu.Unlock()
			if e.onAsync != nil && (len(out.Commands) > 0 || len(out.Echoes) > 0) {
				e.onAsync(out)
			}
		})
	}
}

func (e *Engine) renderLocked() {
	e.lastRender = time.Now()
	panels := make([]any, 0, len(e.panels))
	for _, p := range e.panels {
		res := e.call(p.render)
		var blocks any = []any{}
		if len(res) > 0 {
			blocks = toBlocks(toGo(res[0]))
		}
		panels = append(panels, map[string]any{"name": p.name, "blocks": blocks})
	}
	frame, err := json.Marshal(map[string]any{"panels": panels})
	if err != nil {
		e.echoErr(err)
		return
	}
	if string(frame) == string(e.frame) {
		return
	}
	e.frame = frame
	if e.onFrame != nil {
		e.onFrame(frame)
	}
}

// toBlocks accepts one block or a list of blocks.
func toBlocks(v any) any {
	if m, ok := v.(map[string]any); ok {
		if _, isBlock := m["block"]; isBlock {
			return []any{m}
		}
	}
	return v
}

// toGo converts a Lua value to JSON-ready Go data: a table with only 1..n keys
// becomes a list, any other table an object.
func toGo(v lua.LValue) any {
	switch x := v.(type) {
	case lua.LString:
		return string(x)
	case lua.LNumber:
		return float64(x)
	case lua.LBool:
		return bool(x)
	case *lua.LTable:
		n := x.Len()
		isList := n > 0
		count := 0
		x.ForEach(func(k, _ lua.LValue) {
			count++
			if _, ok := k.(lua.LNumber); !ok {
				isList = false
			}
		})
		if isList && count == n {
			list := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				list = append(list, toGo(x.RawGetInt(i)))
			}
			return list
		}
		if count == 0 {
			return []any{}
		}
		obj := map[string]any{}
		x.ForEach(func(k, val lua.LValue) {
			obj[lua.LVAsString(k)] = toGo(val)
		})
		return obj
	}
	return nil
}

func snapshot(v lua.LValue) string {
	b, _ := json.Marshal(toGo(v))
	return string(b)
}

// tortillaPattern turns a Tortilla/RubyMUD %N pattern into a regexp: %1..%9
// capture any text, everything else is literal, ^ and $ anchor. A pattern
// written /like this/ is a Go regexp as is.
func tortillaPattern(p string) (*regexp.Regexp, error) {
	if len(p) >= 2 && strings.HasPrefix(p, "/") && strings.HasSuffix(p, "/") {
		return regexp.Compile(p[1 : len(p)-1])
	}
	var b strings.Builder
	rest := p
	if strings.HasPrefix(rest, "^") {
		b.WriteString("^")
		rest = rest[1:]
	}
	anchorEnd := strings.HasSuffix(rest, "$")
	if anchorEnd {
		rest = rest[:len(rest)-1]
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] == '%' && i+1 < len(rest) && rest[i+1] >= '0' && rest[i+1] <= '9' {
			b.WriteString("(.*?)")
			i++
			continue
		}
		j := i
		for j < len(rest) && !(rest[j] == '%' && j+1 < len(rest) && rest[j+1] >= '0' && rest[j+1] <= '9') {
			j++
		}
		b.WriteString(regexp.QuoteMeta(rest[i:j]))
		i = j - 1
	}
	if anchorEnd {
		b.WriteString("$")
	} else if trailingCapture.MatchString(p) {
		// a trailing capture takes the rest of the line
		s := b.String()
		b.Reset()
		b.WriteString(strings.TrimSuffix(s, "(.*?)") + "(.*)")
	}
	return regexp.Compile(b.String())
}

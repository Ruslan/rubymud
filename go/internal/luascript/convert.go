package luascript

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	lua "github.com/yuin/gopher-lua"
)

// toBlocks accepts one block or a list of blocks.
func toBlocks(v any) any {
	if m, ok := v.(map[string]any); ok {
		if _, isBlock := m["block"]; isBlock {
			return []any{m}
		}
	}
	if v == nil {
		return []any{}
	}
	return v
}

// Limits of one conversion of a Lua value (a panel's render result, a watch
// selector's value): a table that shares subtables ({t, t} nested 30 deep)
// would otherwise expand exponentially.
const (
	maxConvertValues = 100_000
	maxConvertBytes  = 1 << 20
	maxConvertDepth  = 32
)

type converter struct {
	ctx    context.Context
	values int
	bytes  int
	path   []*lua.LTable // tables being converted: a cycle becomes null
}

var errConvertTooBig = fmt.Errorf("the value is too large (more than %d values or %d bytes)", maxConvertValues, maxConvertBytes)

// toGo converts a Lua value to JSON-ready Go data: a table with only 1..n
// keys becomes a list, any other table an object; a table that contains
// itself becomes null. Runs on the script's worker: it stops on the call's
// context and past maxConvertValues values or maxConvertBytes bytes.
func toGo(L *lua.LState, v lua.LValue) (out any, err error) {
	c := &converter{ctx: L.Context()}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(error)
			if !ok || !(e == errConvertTooBig || e == context.DeadlineExceeded || e == context.Canceled) {
				panic(r)
			}
			out, err = nil, e
		}
	}()
	return c.conv(v), nil
}

func (c *converter) count(bytes int) {
	c.values++
	c.bytes += bytes
	if c.values > maxConvertValues || c.bytes > maxConvertBytes {
		panic(errConvertTooBig)
	}
	if c.values&1023 == 0 && c.ctx != nil && c.ctx.Err() != nil {
		panic(c.ctx.Err())
	}
}

func (c *converter) conv(v lua.LValue) any {
	switch x := v.(type) {
	case lua.LString:
		c.count(len(x) + 2)
		return string(x)
	case lua.LNumber:
		c.count(8)
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil // not JSON
		}
		return f
	case lua.LBool:
		c.count(5)
		return bool(x)
	case *lua.LTable:
		c.count(2)
		if len(c.path) >= maxConvertDepth {
			return nil
		}
		for _, p := range c.path {
			if p == x {
				return nil
			}
		}
		c.path = append(c.path, x)
		defer func() { c.path = c.path[:len(c.path)-1] }()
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
				list = append(list, c.conv(x.RawGetInt(i)))
			}
			return list
		}
		if count == 0 {
			return []any{}
		}
		obj := make(map[string]any, count)
		x.ForEach(func(k, val lua.LValue) {
			key := lua.LVAsString(k)
			c.count(len(key) + 3)
			obj[key] = c.conv(val)
		})
		return obj
	}
	return nil
}

// snapshot is a watch value's comparison key (JSON of toGo).
func snapshot(L *lua.LState, v lua.LValue) (string, error) {
	g, err := toGo(L, v)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(g)
	return string(b), err
}

package luascript

import (
	"encoding/json"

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

// toGo converts a Lua value to JSON-ready Go data: a table with only 1..n keys
// becomes a list, any other table an object. Depth is capped so a cyclic table
// cannot recurse forever.
func toGo(v lua.LValue) any { return toGoDepth(v, 0) }

func toGoDepth(v lua.LValue, depth int) any {
	if depth > 32 {
		return nil
	}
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
				list = append(list, toGoDepth(x.RawGetInt(i), depth+1))
			}
			return list
		}
		if count == 0 {
			return []any{}
		}
		obj := map[string]any{}
		x.ForEach(func(k, val lua.LValue) {
			obj[lua.LVAsString(k)] = toGoDepth(val, depth+1)
		})
		return obj
	}
	return nil
}

func snapshot(v lua.LValue) string {
	b, _ := json.Marshal(toGo(v))
	return string(b)
}

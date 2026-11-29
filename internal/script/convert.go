package script

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"

	lua "github.com/yuin/gopher-lua"
)

// luaToJSON encodes a Lua value as JSON. Only nil, booleans, finite numbers,
// strings and tables are representable; a table is an array if its keys are
// exactly 1..n, otherwise an object whose keys must all be strings. Anything
// that would not round-trip is rejected.
func luaToJSON(v lua.LValue) (string, error) {
	var out []byte
	out, err := appendJSON(out, v, 0)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func appendJSON(out []byte, v lua.LValue, depth int) ([]byte, error) {
	if depth > maxJSONDepth {
		return nil, errors.New("value is nested too deeply (or contains a cycle)")
	}
	if len(out) > MaxValueBytes {
		return nil, fmt.Errorf("value exceeds %d bytes", MaxValueBytes)
	}
	switch x := v.(type) {
	case *lua.LNilType:
		return append(out, "null"...), nil
	case lua.LBool:
		return strconv.AppendBool(out, bool(x)), nil
	case lua.LNumber:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, errors.New("cannot store NaN or infinity")
		}
		return strconv.AppendFloat(out, f, 'g', -1, 64), nil
	case lua.LString:
		b, err := json.Marshal(string(x))
		if err != nil {
			return nil, err
		}
		return append(out, b...), nil
	case *lua.LTable:
		return appendTableJSON(out, x, depth)
	default:
		return nil, fmt.Errorf("cannot store a %s value", v.Type())
	}
}

func appendTableJSON(out []byte, t *lua.LTable, depth int) ([]byte, error) {
	n := t.Len() // length of the 1..n sequence
	total := 0
	t.ForEach(func(lua.LValue, lua.LValue) { total++ })

	var err error
	if total == n { // empty tables and pure arrays
		out = append(out, '[')
		for i := 1; i <= n; i++ {
			if i > 1 {
				out = append(out, ',')
			}
			if out, err = appendJSON(out, t.RawGetInt(i), depth+1); err != nil {
				return nil, err
			}
		}
		return append(out, ']'), nil
	}

	type entry struct {
		key string
		val lua.LValue
	}
	entries := make([]entry, 0, total)
	var bad error
	t.ForEach(func(k, v lua.LValue) {
		ks, ok := k.(lua.LString)
		if !ok && bad == nil {
			bad = errors.New("tables must be arrays or have only string keys")
		}
		entries = append(entries, entry{string(ks), v})
	})
	if bad != nil {
		return nil, bad
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
	out = append(out, '{')
	for i, e := range entries {
		if i > 0 {
			out = append(out, ',')
		}
		kb, _ := json.Marshal(e.key)
		out = append(out, kb...)
		out = append(out, ':')
		if out, err = appendJSON(out, e.val, depth+1); err != nil {
			return nil, err
		}
	}
	return append(out, '}'), nil
}

func jsonToLua(L *lua.LState, raw string) (lua.LValue, error) {
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil, err
	}
	return toLua(L, decoded), nil
}

func toLua(L *lua.LState, v any) lua.LValue {
	switch x := v.(type) {
	case nil:
		return lua.LNil
	case bool:
		return lua.LBool(x)
	case float64:
		return lua.LNumber(x)
	case string:
		return lua.LString(x)
	case []any:
		t := L.CreateTable(len(x), 0)
		for _, e := range x {
			t.Append(toLua(L, e))
		}
		return t
	case map[string]any:
		t := L.CreateTable(0, len(x))
		for k, e := range x {
			t.RawSetString(k, toLua(L, e))
		}
		return t
	}
	return lua.LNil
}

package script

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	lua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/parse"
)

// luaUnsafe are the base functions that a script does not get: they
// read files, load code or change the collector.
var luaUnsafe = []string{"dofile", "loadfile", "load", "loadstring", "module", "require", "collectgarbage", "_printregs", "getfenv", "setfenv", "newproxy"}

// luaEngine is the Lua language.
var luaEngine = engine[*lua.FunctionProto]{
	compile: func(name string, src []byte) (*lua.FunctionProto, error) {
		chunk, err := parse.Parse(bytes.NewReader(src), name)
		if err != nil {
			return nil, err
		}
		return lua.Compile(chunk, name)
	},
	exec: execLua,
}

// execLua runs a compiled chunk on a session, in a new state with only
// the safe libraries: base (without luaUnsafe), table, string and math.
func execLua(s *session, proto *lua.FunctionProto) error {
	L := lua.NewState(lua.Options{SkipOpenLibs: true, CallStackSize: 200, RegistrySize: 1024, RegistryMaxSize: 1 << 20})
	defer L.Close()
	for _, lib := range []struct {
		name string
		open lua.LGFunction
	}{{lua.BaseLibName, lua.OpenBase}, {lua.TabLibName, lua.OpenTable}, {lua.StringLibName, lua.OpenString}, {lua.MathLibName, lua.OpenMath}} {
		L.Push(L.NewFunction(lib.open))
		L.Push(lua.LString(lib.name))
		L.Call(1, 0)
	}
	for _, n := range luaUnsafe {
		L.SetGlobal(n, lua.LNil)
	}
	L.SetGlobal("print", L.NewFunction(func(L *lua.LState) int {
		parts := make([]any, L.GetTop())
		for i := range parts {
			parts[i] = L.ToStringMeta(L.Get(i + 1)).String()
		}
		s.env.log.Info("script: "+fmt.Sprint(parts...), "call", s.id())
		return 0
	}))
	for i := range builtins {
		b := &builtins[i]
		L.SetGlobal(b.name, L.NewFunction(func(L *lua.LState) int {
			pos := make([]any, L.GetTop())
			for i := range pos {
				g, err := fromLua(L.Get(i + 1))
				if err != nil {
					L.RaiseError("%s: %v", b.name, err)
				}
				pos[i] = g
			}
			r, err := s.callBuiltin(b, pos, nil)
			if err != nil {
				L.RaiseError("%v", err)
			}
			L.Push(toLua(L, r))
			return 1
		}))
	}
	L.SetGlobal("caller", toLua(L, s.callerInfo()))
	L.SetGlobal("args", toLua(L, s.args))

	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	L.SetContext(ctx)
	L.Push(L.NewFunctionFromProto(proto))
	return L.PCall(0, 0, nil)
}

// fromLua converts an argument to a Go value: nil, a string, an int
// or a bool.
func fromLua(v lua.LValue) (any, error) {
	switch v := v.(type) {
	case *lua.LNilType:
		return nil, nil
	case lua.LString:
		return string(v), nil
	case lua.LBool:
		return bool(v), nil
	case lua.LNumber:
		n := int(v)
		if lua.LNumber(n) != v {
			return nil, fmt.Errorf("%v is not a whole number", v)
		}
		return n, nil
	case *lua.LTable:
		m := map[string]any{}
		var err error
		v.ForEach(func(k, val lua.LValue) {
			ks, ok := k.(lua.LString)
			if !ok {
				err = fmt.Errorf("a table key %s is not a string", k.Type())
				return
			}
			if _, ok := val.(*lua.LTable); ok {
				err = errors.New("a table in a table is not allowed")
				return
			}
			g, e := fromLua(val)
			if e != nil {
				err = e
			}
			m[string(ks)] = g
		})
		return m, err
	}
	return nil, fmt.Errorf("a %s is not a string, a number, a boolean or a table", v.Type())
}

// toLua converts a result of a builtin to a Lua value.
func toLua(L *lua.LState, v any) lua.LValue {
	switch v := v.(type) {
	case string:
		return lua.LString(v)
	case int:
		return lua.LNumber(v)
	case bool:
		return lua.LBool(v)
	case []string:
		t := L.CreateTable(len(v), 0)
		for _, s := range v {
			t.Append(lua.LString(s))
		}
		return t
	case map[string]any:
		t := L.CreateTable(0, len(v))
		for _, k := range slices.Sorted(maps.Keys(v)) {
			t.RawSetString(k, toLua(L, v[k]))
		}
		return t
	}
	return lua.LNil
}

package script

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// maxSteps is the most Starlark steps of one script. It stops a loop
// that does not end; time in builtins (speech, keys) does not count.
const maxSteps = 50_000_000

// starlarkOptions are the language options: while loops and if/for at
// the top level, which a dialplan script needs.
var starlarkOptions = &syntax.FileOptions{While: true, TopLevelControl: true, GlobalReassign: true}

// starlarkNames are the predeclared names, for the compiler.
var starlarkNames = func() map[string]bool {
	m := map[string]bool{"caller": true, "args": true}
	for _, b := range builtins {
		m[b.name] = true
	}
	return m
}()

// starlarkEngine is the Starlark language.
var starlarkEngine = engine[*starlark.Program]{
	compile: func(name string, src []byte) (*starlark.Program, error) {
		_, prog, err := starlark.SourceProgramOptions(starlarkOptions, name, src, func(n string) bool { return starlarkNames[n] })
		return prog, err
	},
	exec: execStarlark,
}

// execStarlark runs a compiled program on a session.
func execStarlark(s *session, prog *starlark.Program) error {
	th := &starlark.Thread{
		Name:  s.id(),
		Print: func(_ *starlark.Thread, msg string) { s.env.log.Info("script: "+msg, "call", s.id()) },
		Load: func(*starlark.Thread, string) (starlark.StringDict, error) {
			return nil, errors.New("load is not available")
		},
	}
	th.SetMaxExecutionSteps(maxSteps)
	stop := context.AfterFunc(s.ctx, func() { th.Cancel("the call ended") })
	defer stop()

	pre := starlark.StringDict{}
	for i := range builtins {
		b := &builtins[i]
		pre[b.name] = starlark.NewBuiltin(b.name, func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			pos := make([]any, len(args))
			for i, v := range args {
				g, err := fromStarlark(v)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", b.name, err)
				}
				pos[i] = g
			}
			named := make(map[string]any, len(kwargs))
			for _, kv := range kwargs {
				g, err := fromStarlark(kv[1])
				if err != nil {
					return nil, fmt.Errorf("%s: %w", b.name, err)
				}
				named[string(kv[0].(starlark.String))] = g
			}
			r, err := s.callBuiltin(b, pos, named)
			if err != nil {
				return nil, err
			}
			return toStarlark(r), nil
		})
	}
	pre["caller"] = toStarlark(s.callerInfo())
	pre["args"] = toStarlark(s.args)
	pre.Freeze()
	_, err := prog.Init(th, pre)
	return err
}

// fromStarlark converts an argument to a Go value: None, a string, an
// int or a bool.
func fromStarlark(v starlark.Value) (any, error) {
	switch v := v.(type) {
	case starlark.NoneType:
		return nil, nil
	case starlark.String:
		return string(v), nil
	case starlark.Bool:
		return bool(v), nil
	case starlark.Int:
		n, ok := v.Int64()
		if !ok || n != int64(int(n)) {
			return nil, fmt.Errorf("%v is too large", v)
		}
		return int(n), nil
	case *starlark.Dict:
		m := make(map[string]any, v.Len())
		for _, kv := range v.Items() {
			k, ok := kv[0].(starlark.String)
			if !ok {
				return nil, fmt.Errorf("a dict key %s is not a string", kv[0].Type())
			}
			g, err := fromStarlark(kv[1])
			if err != nil {
				return nil, err
			}
			if _, ok := g.(map[string]any); ok {
				return nil, errors.New("a dict in a dict is not allowed")
			}
			m[string(k)] = g
		}
		return m, nil
	}
	return nil, fmt.Errorf("a %s is not a string, an int, a bool or a dict", v.Type())
}

// toStarlark converts a result of a builtin to a frozen Starlark
// value.
func toStarlark(v any) starlark.Value {
	var r starlark.Value
	switch v := v.(type) {
	case string:
		r = starlark.String(v)
	case int:
		r = starlark.MakeInt(v)
	case bool:
		r = starlark.Bool(v)
	case []string:
		l := make([]starlark.Value, len(v))
		for i, s := range v {
			l[i] = starlark.String(s)
		}
		r = starlark.NewList(l)
	case map[string]any:
		d := starlark.NewDict(len(v))
		for _, k := range slices.Sorted(maps.Keys(v)) {
			d.SetKey(starlark.String(k), toStarlark(v[k]))
		}
		r = d
	default:
		return starlark.None
	}
	r.Freeze()
	return r
}

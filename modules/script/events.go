package script

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
	"go.starlark.net/starlark"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/pin"
)

// Events runs event scripts: scripts with no call, for example at the
// start and the end of each call. They have the builtins that need no
// call (lookup, store, log, digits), and the "caller" global is the
// data of the event.
type Events struct {
	star *app[*starlark.Program]
	lua  *app[*lua.FunctionProto]
}

// NewEvents returns the runner of the event scripts of a directory.
//
//   - dir: the script directory; a script cannot open a file outside it.
//   - maxTime: the longest time of one script.
//   - lookups: the named lookup sources; nil for none.
//   - log: the log.
func NewEvents(dir string, maxTime time.Duration, lookups module.Lookups, log *slog.Logger) (*Events, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("script: %w", err)
	}
	e := &env{fsys: root.FS(), speaker: noSpeech{}, pin: &pin.Default, log: log, maxTime: maxTime, lookups: lookups}
	return &Events{
		star: &app[*starlark.Program]{eng: starlarkEngine, env: e, cache: map[string]cached[*starlark.Program]{}},
		lua:  &app[*lua.FunctionProto]{eng: luaEngine, env: e, cache: map[string]cached[*lua.FunctionProto]{}},
	}, nil
}

// Run runs one event script. The extension of the file (.star or .lua)
// selects the language.
//
//   - ctx: the script stops when it ends, or after maxTime.
//   - file: the file name in the script directory.
//   - data: the event, for the "caller" global of the script.
func (ev *Events) Run(ctx context.Context, file string, data map[string]any) error {
	switch {
	case strings.HasSuffix(file, ".star"):
		return runEvent(ctx, ev.star, file, data)
	case strings.HasSuffix(file, ".lua"):
		return runEvent(ctx, ev.lua, file, data)
	}
	return fmt.Errorf("script %s: not a .star or a .lua file", file)
}

// runEvent compiles (or takes from the cache) and runs one event script
// of a language.
func runEvent[P any](ctx context.Context, a *app[P], file string, data map[string]any) error {
	prog, err := a.program(file)
	if err != nil {
		return fmt.Errorf("script %s: %w", file, err)
	}
	ctx, cancel := context.WithTimeout(ctx, a.env.maxTime)
	defer cancel()
	s := &session{ctx: ctx, env: a.env, event: data}
	err = s.result(a.eng.exec(s, prog))
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("script %s: %w", file, err)
	}
	return nil
}

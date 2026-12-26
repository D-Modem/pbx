// Package script runs dialplan scripts in Starlark and in Lua. The two
// languages have the same functions (builtins), so that a script can
// use the language that its author knows.
//
// The package registers these apps:
//
//   - app.starlark: runs a Starlark script (.star)
//   - app.lua: runs a Lua 5.1 script (.lua)
//
// A route gives the file name and the arguments of the script:
//
//	"500": { "app": "app.lua", "args": ["voicemail.lua", "${EXTEN}"] }
package script

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/pin"
)

func init() {
	module.RegisterApp("app.starlark", provision(starlarkEngine))
	module.RegisterApp("app.lua", provision(luaEngine))
}

// Config is the configuration of app.starlark and app.lua.
type Config struct {
	// Dir is the directory of the scripts and their sounds. A script
	// cannot open a file outside it. Default "scripts".
	Dir string `json:"dir"`
	// MaxTime is the longest time of one script on one call, in
	// seconds. Default 3600.
	MaxTime int `json:"max_time"`
}

// env is what the scripts of one app take from the host.
type env struct {
	fsys    fs.FS // the script directory (an os.Root)
	speaker module.Speaker
	asr     module.Recognizer // nil if the host has none
	dir     module.Directory  // nil if the host has none
	clients module.Clients    // nil if the host has none
	lookups module.Lookups    // the named lookup sources; nil if the host has none
	pin     *pin.Checker
	log     *slog.Logger
	maxTime time.Duration
}

// wav reads a WAV file of the script directory.
func (e *env) wav(name string) (tone.Source, error) {
	f, err := e.fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return prompt.ReadWAV(f, name)
}

// engine is one script language. P is its compiled program.
type engine[P any] struct {
	// compile compiles a script.
	compile func(name string, src []byte) (P, error)
	// exec runs a compiled script on a session.
	exec func(s *session, prog P) error
}

// cached is a compiled script and the file state that it came from.
type cached[P any] struct {
	mod  time.Time
	size int64
	prog P
}

// app is an instance of app.starlark or app.lua.
type app[P any] struct {
	eng engine[P]
	env *env

	mu    sync.Mutex
	cache map[string]cached[P] // by file name
}

// provision makes the provision function of a language.
func provision[P any](eng engine[P]) func(module.Host) (module.RunFunc, error) {
	return func(host module.Host) (module.RunFunc, error) {
		cfg := Config{Dir: "scripts", MaxTime: 3600}
		e := &env{speaker: noSpeech{}, pin: &pin.Default, log: slog.Default()}
		if host != nil {
			if err := host.Decode(&cfg); err != nil {
				return nil, err
			}
			e.log = host.Logger()
			if sp, ok := host.(module.Speaker); ok {
				e.speaker = sp
			}
			if r, ok := host.(module.Recognizer); ok {
				e.asr = r
			}
			if d, ok := host.(module.Directory); ok {
				e.dir = d
			}
			if c, ok := host.(module.Clients); ok {
				e.clients = c
			}
			if l, ok := host.(module.Lookups); ok {
				e.lookups = l
			}
		}
		if cfg.MaxTime <= 0 {
			return nil, fmt.Errorf("script: max_time=%d is not a positive number of seconds", cfg.MaxTime)
		}
		root, err := os.OpenRoot(cfg.Dir)
		if err != nil {
			return nil, fmt.Errorf("script: %w", err)
		}
		e.fsys, e.maxTime = root.FS(), time.Duration(cfg.MaxTime)*time.Second
		a := &app[P]{eng: eng, env: e, cache: make(map[string]cached[P])}
		return a.run, nil
	}
}

// program returns the compiled script of a file. It compiles the file
// again if the file changed, so that a change needs no restart.
//
//   - name: the file name in the script directory.
func (a *app[P]) program(name string) (P, error) {
	var zero P
	st, err := fs.Stat(a.env.fsys, name)
	if err != nil {
		return zero, err
	}
	a.mu.Lock()
	c, ok := a.cache[name]
	a.mu.Unlock()
	if ok && c.mod.Equal(st.ModTime()) && c.size == st.Size() {
		return c.prog, nil
	}
	src, err := fs.ReadFile(a.env.fsys, name)
	if err != nil {
		return zero, err
	}
	prog, err := a.eng.compile(name, src)
	if err != nil {
		return zero, err
	}
	a.mu.Lock()
	a.cache[name] = cached[P]{mod: st.ModTime(), size: st.Size(), prog: prog}
	a.mu.Unlock()
	return prog, nil
}

// run is the Run function of the app.
//
//   - args: args[0] is the file name of the script in the script
//     directory. The other arguments go to the script as "args".
func (a *app[P]) run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 {
		return errors.New("script: no script file")
	}
	prog, err := a.program(args[0])
	if err != nil {
		return fmt.Errorf("script: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, a.env.maxTime)
	defer cancel()
	s := newSession(ctx, call, a.env, args[1:])
	defer s.close()
	err = s.result(a.eng.exec(s, prog))
	if err != nil {
		if _, ok := errors.AsType[*module.Goto](err); !ok {
			err = fmt.Errorf("script %s: %w", args[0], err)
		}
	}
	return err
}

// noSpeech is the speaker of a host with no speech engine.
type noSpeech struct{}

// Speak returns module.ErrNoSpeech.
func (noSpeech) Speak(context.Context, string) ([]int16, error) { return nil, module.ErrNoSpeech }

// Package clock is the app.clock module: the speaking clock of the
// D-Modem speaking-clock repository, with all of its voices. It runs
// the program sclock-render of that repository for each call and plays
// its audio. The speaking clock is under the GPL; a separate program
// keeps it apart from the code of D-PBX.
package clock

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/sandbox"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.clock", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// Config is the configuration of app.clock.
type Config struct {
	Command string            `json:"command"` // the path of sclock-render; default "sclock-render" in PATH
	Voices  string            `json:"voices"`  // the voices directory of the speaking clock (required)
	Options map[string]string `json:"options"` // settings of speakingclock.conf, for example the programs of the live voices
}

// The limits of one call.
const (
	defaultTime = 15 * time.Minute
	chunk       = 3600 // the seconds of audio of one run of sclock-render: its maximum
)

// safeArg is the form of a voice name or a time zone, so that an
// argument cannot be read as an option of sclock-render.
var safeArg = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_+./-]*$`)

// App is the speaking clock app.
type App struct {
	cfg Config
	now func() time.Time // the clock; tests change it
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision reads the configuration.
func (a *App) Provision(host module.Host) error {
	if host != nil {
		if err := host.Decode(&a.cfg); err != nil {
			return err
		}
	}
	if a.cfg.Command == "" {
		a.cfg.Command = "sclock-render"
	}
	a.now = time.Now
	return nil
}

// Validate makes sure that the voices directory is set.
func (a *App) Validate() error {
	if a.cfg.Voices == "" {
		return errors.New(`app.clock: set "voices" to the voices directory of the speaking clock`)
	}
	for k, v := range a.cfg.Options {
		if strings.ContainsAny(k, "=\n") || strings.Contains(v, "\n") {
			return fmt.Errorf("app.clock: option %q is not valid", k)
		}
	}
	return nil
}

// Run answers the call and says the time until the caller hangs up or
// the time limit is over.
//
//   - args: args[0] is the voice, for example "tim-pat-simmons".
//     args[1], if given, is the time zone, for example
//     "Europe/London"; default the zone of the system. "time=" is the
//     longest call in seconds (default 900).
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	var pos []string
	limit := defaultTime
	for _, arg := range args {
		if v, ok := strings.CutPrefix(arg, "time="); ok {
			s, err := strconv.Atoi(v)
			if err != nil || s <= 0 {
				return fmt.Errorf("app.clock: time=%q is not a number of seconds", v)
			}
			limit = time.Duration(s) * time.Second
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) == 0 {
		return errors.New("app.clock: no voice")
	}
	for _, p := range pos[:min(len(pos), 2)] {
		if !safeArg.MatchString(p) {
			return fmt.Errorf("app.clock: %q is not a voice or a time zone", p)
		}
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	p := tone.NewPlayer(call.Media())
	for ctx.Err() == nil {
		if err := a.play(ctx, p, pos); err != nil && ctx.Err() == nil {
			return err
		}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return call.Hangup(context.WithoutCancel(ctx), 16)
	}
	return nil
}

// play runs sclock-render for one chunk and plays its audio. The
// audio starts at a whole second, and play waits for that second, so
// that the caller hears each tick at the true time.
//
//   - pos: the voice and the optional time zone.
func (a *App) play(ctx context.Context, p *tone.Player, pos []string) error {
	start := a.now().Truncate(time.Second).Add(time.Second)
	args := []string{"-v", a.cfg.Voices}
	for k, v := range a.cfg.Options {
		args = append(args, "-o", k+"="+v)
	}
	args = append(args, pos[0], strconv.FormatInt(start.Unix(), 10), strconv.Itoa(chunk), "/dev/stdout")
	if len(pos) > 1 {
		args = append(args, pos[1])
	}
	cmd := exec.CommandContext(ctx, a.cfg.Command, args...)
	defer sandbox.Apply(cmd, sandbox.Media)()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("app.clock: %w", err)
	}
	// Wait for the start second while the program renders into the
	// pipe.
	if !sleepUntil(ctx, start) {
		cmd.Wait()
		return ctx.Err()
	}
	perr := p.Play(ctx, tone.Stream(out), 0)
	werr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if werr != nil {
		return fmt.Errorf("app.clock: %s: %w: %s", a.cfg.Command, werr, strings.TrimSpace(stderr.String()))
	}
	if perr == nil && time.Since(start) < time.Second {
		// A chunk is one hour; a short one is a fault, and Run must not
		// start the program again and again.
		return fmt.Errorf("app.clock: %s made no audio", a.cfg.Command)
	}
	return perr
}

// sleepUntil waits until t or the end of ctx. It tells if t came.
func sleepUntil(ctx context.Context, t time.Time) bool {
	timer := time.NewTimer(time.Until(t))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

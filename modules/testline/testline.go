// Package testline has the telephone company test lines: apps that
// send test tones, answer in known ways, or join two calls, to examine
// a line, an ATA, a trunk or a modem. They follow the D-Modem test lines
// for FreePBX (frontend/freepbx/testlines in the D-Modem repository).
//
// The package registers these apps:
//
//   - app.milliwatt: 1004 Hz at 0 dBm0, continuous or as a 102 type line
//   - app.tone: any tone, with optional ringing before the answer
//   - app.ringing: rings and does not answer
//   - app.hangup: rejects the call with a cause, for example busy
//   - app.loop: the two sides of a loop-around test line
package testline

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// maxTime is the longest time of a test line, so that a forgotten call
// does not stay up. An argument "time=" changes it.
const maxTime = 10 * time.Minute

// The Q.850 causes that the apps use.
const (
	causeNormal     = 16
	causeBusy       = 17
	causeNoAnswer   = 19
	causeCongestion = 34
)

// app is one test line app: a registry entry and its run function.
// All apps of the package share it, so that each app is only its run
// function.
type app struct {
	info module.Info
	run  func(ctx context.Context, call module.Call, args []string) error
}

// ModuleInfo returns the registry entry of the app.
func (a *app) ModuleInfo() module.Info { return a.info }

// Run runs the app on a call.
func (a *app) Run(ctx context.Context, call module.Call, args []string) error {
	return a.run(ctx, call, args)
}

// register adds an app to the module registry.
//
//   - id: the module ID.
//   - run: the function of the app.
func register(id string, run func(ctx context.Context, call module.Call, args []string) error) {
	var info module.Info
	info = module.Info{ID: id, New: func() module.Module { return &app{info: info, run: run} }}
	module.Register(info)
}

func init() {
	register("app.milliwatt", runMilliwatt)
	register("app.tone", runTone)
	register("app.ringing", runRinging)
	register("app.hangup", runHangup)
	register("app.loop", newLoops().run)
}

// options are the "key=value" arguments of an app.
type options map[string]string

// parseOptions splits the arguments into positional arguments and
// key=value options.
func parseOptions(args []string) ([]string, options) {
	var pos []string
	opts := options{}
	for _, a := range args {
		if k, v, ok := strings.Cut(a, "="); ok {
			opts[k] = v
		} else {
			pos = append(pos, a)
		}
	}
	return pos, opts
}

// seconds returns an option in seconds, or def if it is not set.
func (o options) seconds(key string, def time.Duration) (time.Duration, error) {
	v, ok := o[key]
	if !ok {
		return def, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("%s=%q is not a number of seconds", key, v)
	}
	return time.Duration(f * float64(time.Second)), nil
}

// play answers the call, plays the source for at most d, and hangs up
// with cause 16 (normal clearing).
func play(ctx context.Context, call module.Call, src tone.Source, d time.Duration) error {
	if err := call.Answer(ctx); err != nil {
		return err
	}
	err := tone.NewPlayer(call.Media()).Play(ctx, src, d)
	if ctx.Err() != nil {
		return nil // the caller hung up
	}
	return errors.Join(err, call.Hangup(ctx, causeNormal))
}

// wait waits for d or for the end of the call. It tells if the call
// is still up.
func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

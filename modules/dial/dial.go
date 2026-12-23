// Package dial is the app.dial module: it connects a call to another
// leg, as Dial does in Asterisk.
package dial

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/cn"
	"github.com/D-Modem/pbx/module"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.dial", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// App is the dial application.
type App struct {
	sw    module.Switch
	music module.Music // nil if the core has no music on hold
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision keeps the switch of the core.
func (a *App) Provision(host module.Host) error {
	sw, ok := host.(module.Switch)
	if !ok {
		return errors.New("app.dial: the host cannot make calls")
	}
	a.sw = sw
	a.music, _ = host.(module.Music)
	return nil
}

// Run dials the target and bridges it to the call.
//
//   - call: the incoming call. It is answered only when the target
//     answers, with the same codec, so that no transcoding is
//     necessary.
//   - args: args[0] is the target, for example "sip:201". args[1], if
//     given, is the ring time in seconds (default 60). "data" in any
//     later position sets data mode on both legs. "nocn" in any later
//     position turns off the comfort noise of a voice bridge.
//     "moh=class" selects the class of the music on hold; without it,
//     the default class plays. "nomoh" turns off the music.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 {
		return errors.New("app.dial: no target")
	}
	ring := 60 * time.Second
	if len(args) > 1 {
		var s int
		if _, err := fmt.Sscan(args[1], &s); err == nil && s > 0 {
			ring = time.Duration(s) * time.Second
		}
	}
	mode := media.ModeVoice
	if slices.Contains(args[1:], "data") {
		mode = media.ModeData
		if err := call.SetMode(mode); err != nil {
			return err
		}
	}

	call.Ring(ctx)
	dctx, cancel := context.WithTimeout(ctx, ring)
	caller := call.Caller()
	leg, err := a.sw.Dial(dctx, args[0], module.DialOptions{
		Caller: caller, From: caller.User, Formats: call.Offered(), Mode: mode,
	})
	cancel()
	if err != nil {
		cause := 18 // no user responding: ring time over
		if de, ok := errors.AsType[*module.DialError](err); ok {
			cause = de.Cause
		} else if ctx.Err() != nil {
			return ctx.Err() // the caller hung up
		}
		return errors.Join(err, call.Hangup(ctx, cause))
	}
	defer leg.Hangup(context.WithoutCancel(ctx), 16)

	if err := call.SetFormat(leg.Media().Format()); err != nil {
		return err
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	near, far := call.Media(), leg.Media()
	if mode == media.ModeVoice && !slices.Contains(args[1:], "nocn") {
		// Each side hears noise, not dead silence, when the other side
		// sends no audio. Data mode never gets noise: it stops a modem.
		nf, ff := cn.NewFilter(near, cn.DefaultLevel), cn.NewFilter(far, cn.DefaultLevel)
		// When one side holds the call, the other side hears music.
		if a.music != nil && !slices.Contains(args[1:], "nomoh") {
			class := option(args[1:], "moh=")
			for _, f := range []*cn.Filter{nf, ff} {
				if m, ok := a.music.MusicOnHold(class); ok {
					f.SetMusic(m)
					defer m.Close()
				}
			}
		}
		near, far = nf, ff
	}
	err = media.Bridge(ctx, mode, near, far)
	if ctx.Err() != nil {
		return nil // the caller hung up
	}
	if errors.Is(err, media.ErrClosed) || errors.Is(err, context.Canceled) {
		return nil // the far end hung up
	}
	return err
}

// option returns the value of the first argument with a prefix, for
// example "jazz" for "moh=jazz", or "".
func option(args []string, prefix string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, prefix); ok {
			return v
		}
	}
	return ""
}

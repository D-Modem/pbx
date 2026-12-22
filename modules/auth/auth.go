// Package auth is the app.auth module: the caller keys a user number
// and a PIN, and on success the call goes to another context as that
// user. With it, an anonymous call can leave the jail context.
package auth

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/D-Modem/pbx/guard"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/pin"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.auth", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// Config is the configuration of app.auth.
type Config struct {
	Tries int `json:"tries"` // the entries of one call before it hangs up; default 3
	Wait  int `json:"wait"`  // the seconds to wait for the first key of an entry; default 10
}

// The limits of an entry.
const (
	maxKeys = 20              // the most keys in one entry
	between = 5 * time.Second // the time to wait for each next key
)

// causeRejected is the Q.850 cause of a call that does not log in.
const causeRejected = 21

// App is the log-in application.
type App struct {
	cfg Config
	dir module.Directory
	pin *pin.Checker

	// Tests change these.
	now      func() time.Time
	wait     time.Duration // from Config.Wait
	failTime time.Duration // the time of the reorder tone after a failure
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision reads the configuration and keeps the directory of the
// core.
func (a *App) Provision(host module.Host) error {
	if err := host.Decode(&a.cfg); err != nil {
		return err
	}
	if a.cfg.Tries <= 0 {
		a.cfg.Tries = 3
	}
	if a.cfg.Wait <= 0 {
		a.cfg.Wait = 10
	}
	dir, ok := host.(module.Directory)
	if !ok {
		return errors.New("app.auth: the host has no user directory")
	}
	a.dir, a.pin, a.now = dir, &pin.Default, time.Now
	a.wait, a.failTime = time.Duration(a.cfg.Wait)*time.Second, 2*time.Second
	return nil
}

// Run answers the call and asks for the user and the PIN. Each entry
// ends with "#". A beep asks for the user, and two beeps ask for the
// PIN. On success, three short tones play and the call goes to the
// context of args[0] as an authenticated caller. After Tries failures,
// the call hears reorder tone and hangs up.
//
//   - args: args[0] is the context after the log-in. args[1], if
//     given and not empty, is the number to go to; without it the call
//     keeps the dialled number. "data" in a later position answers in
//     data mode, for a modem app after the log-in: the mode cannot
//     change after the answer.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return errors.New("app.auth: no context")
	}
	if len(args) > 2 && slices.Contains(args[2:], "data") {
		if err := call.SetMode(media.ModeData); err != nil {
			return err
		}
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ep := call.Media()
	keys := dtmf.NewReader(ctx, ep)
	defer keys.Stop() // the next app of a Goto reads the media
	play := tone.NewPlayer(ep)
	beeps := func(n int) tone.Source {
		b := tone.Beep
		b.Count = n
		return b.Source()
	}

	for range a.cfg.Tries {
		keys.Flush()
		if err := play.Play(ctx, beeps(1), 0); err != nil {
			return err
		}
		user, err := keys.Collect(ctx, maxKeys, '#', a.wait, between)
		if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
			return err
		}
		if err := play.Play(ctx, beeps(2), 0); err != nil {
			return err
		}
		entry, err := keys.Collect(ctx, maxKeys, '#', a.wait, between)
		if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
			return err
		}
		// Ask for the PIN also for an unknown user, so that the caller
		// does not learn which users exist.
		c, known := a.dir.Credentials(user)
		if known && a.pin.Check(user, c, entry, a.now()) {
			if err := play.Play(ctx, tone.Accept.Source(), 0); err != nil {
				return err
			}
			g := &module.Goto{Context: args[0], Caller: &guard.Caller{Authenticated: true, User: user, Context: args[0]}}
			if len(args) > 1 {
				g.Exten = args[1] // empty keeps the number
			}
			return g
		}
		if err := play.Play(ctx, tone.Reorder.Source(), a.failTime); err != nil {
			return err
		}
	}
	return call.Hangup(ctx, causeRejected)
}

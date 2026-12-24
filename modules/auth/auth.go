// Package auth has the apps that log in with the keypad: app.auth
// (the caller keys a user number and a PIN, and on success the call
// goes to another context as that user, so that an anonymous call can
// leave the jail context), app.disa (a log-in from outside, then dial
// tone), app.hotdesk (a log-in at a shared phone) and app.pinset (a
// PIN before a route, with an account code for the call record).
package auth

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/pin"
)

// The registry entries of app.auth, app.disa and app.hotdesk. init
// sets them, because each New refers to its own entry.
var info, disaInfo, hotDeskInfo, pinsetInfo module.Info

func init() {
	info = module.Info{ID: "app.auth", New: func() module.Module { return &App{info: info} }}
	disaInfo = module.Info{ID: "app.disa", New: func() module.Module { return &App{info: disaInfo} }}
	hotDeskInfo = module.Info{ID: "app.hotdesk", New: func() module.Module { return &App{info: hotDeskInfo} }}
	module.Register(info)
	module.Register(disaInfo)
	pinsetInfo = module.Info{ID: "app.pinset", New: func() module.Module { return &App{info: pinsetInfo} }}
	module.Register(hotDeskInfo)
	module.Register(pinsetInfo)
}

// Config is the configuration of app.auth.
type Config struct {
	Tries int `json:"tries"` // the entries of one call before it hangs up; default 3
	Wait  int `json:"wait"`  // the seconds to wait for the first key of an entry; default 10
	// Callers are the caller numbers that can use app.disa, as
	// prefixes, for example "+1555123"; empty for all.
	Callers []string `json:"callers"`
	// Ban is the minutes that app.disa refuses a caller number after
	// Tries failed log-ins in one call; default 60. Two such calls in
	// an hour start the ban.
	Ban int `json:"ban"`

	// Desks are the device accounts that can be hot desks
	// (app.hotdesk), as prefixes, for example "desk"; empty for all
	// local phones.
	Desks []string `json:"desks"`
	// Logout is the time of day, as "HH:MM", when app.hotdesk logs out
	// all users; empty for none.
	Logout string `json:"logout"`
	// Hours is the longest log-in of app.hotdesk; 0 for no limit.
	Hours int `json:"hours"`
	// File keeps the log-ins of app.hotdesk over a restart; default
	// /var/spool/dpbx/hotdesk.json.
	File string `json:"file"`

	// Sets are the PIN sets of app.pinset, by name.
	Sets map[string]Pinset `json:"sets"`
}

// The limits of an entry.
const (
	maxKeys = 20              // the most keys in one entry
	between = 5 * time.Second // the time to wait for each next key
)

// causeRejected is the Q.850 cause of a call that does not log in.
const causeRejected = 21

// App is app.auth, app.disa or app.hotdesk. The apps share the log-in.
type App struct {
	info module.Info
	cfg  Config
	dir  module.Directory
	pin  *pin.Checker
	// bans are the caller numbers that failed the log-in of app.disa.
	bans *guard.Banlist
	log  *slog.Logger
	// desks keeps the log-ins of app.hotdesk.
	desks  module.HotDesks
	saveMu sync.Mutex // for the file of the log-ins

	// Tests change these.
	now      func() time.Time
	wait     time.Duration // from Config.Wait
	failTime time.Duration // the time of the reorder tone after a failure
}

// ModuleInfo returns the registry entry of the module.
func (a *App) ModuleInfo() module.Info { return a.info }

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
	a.dir, a.pin, a.now, a.log = dir, &pin.Default, time.Now, host.Logger()
	a.wait, a.failTime = time.Duration(a.cfg.Wait)*time.Second, 2*time.Second
	if a.cfg.Ban <= 0 {
		a.cfg.Ban = 60
	}
	a.bans = guard.NewBanlist(2, time.Hour, time.Duration(a.cfg.Ban)*time.Minute, nil)
	switch a.info.ID {
	case hotDeskInfo.ID:
		return a.provisionHotDesk(host)
	case pinsetInfo.ID:
		return checkPinsets(a.cfg.Sets)
	}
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
//     data mode, so that the answer prefers CLEARMODE.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	switch a.info.ID {
	case disaInfo.ID:
		return a.disa(ctx, call, args)
	case hotDeskInfo.ID:
		return a.hotdesk(ctx, call, args)
	case pinsetInfo.ID:
		return a.pinset(ctx, call, args)
	}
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
	s := a.session(ctx, call)
	defer s.keys.Stop() // the next app of a Goto reads the media
	user, err := a.login(ctx, s, "")
	if err != nil || user == "" {
		return errors.Join(err, call.Hangup(ctx, causeRejected))
	}
	g := &module.Goto{Context: args[0], Caller: &guard.Caller{Authenticated: true, User: user, Context: args[0]}}
	if len(args) > 1 {
		g.Exten = args[1] // empty keeps the number
	}
	return g
}

// session is the player and the key reader of a call.
type session struct {
	play *tone.Player
	keys *dtmf.Reader
}

// session starts to read the keys of an answered call. Stop the
// reader when the app returns.
func (a *App) session(ctx context.Context, call module.Call) session {
	ep := call.Media()
	return session{play: tone.NewPlayer(ep), keys: dtmf.NewReader(ctx, ep)}
}

// beeps returns n beeps.
func beeps(n int) tone.Source {
	b := tone.Beep
	b.Count = n
	return b.Source()
}

// login asks for the user and the PIN, at most Tries times. It returns
// the user that logged in, or "" after Tries failures.
//
//   - fixed: the user of the PIN; empty asks for the user too.
func (a *App) login(ctx context.Context, s session, fixed string) (string, error) {
	for range a.cfg.Tries {
		s.keys.Flush()
		user := fixed
		if user == "" {
			if err := s.play.Play(ctx, beeps(1), 0); err != nil {
				return "", err
			}
			var err error
			user, err = s.keys.Collect(ctx, maxKeys, '#', a.wait, between)
			if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
				return "", err
			}
		}
		if err := s.play.Play(ctx, beeps(2), 0); err != nil {
			return "", err
		}
		entry, err := s.keys.Collect(ctx, maxKeys, '#', a.wait, between)
		if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
			return "", err
		}
		// Ask for the PIN also for an unknown user, so that the caller
		// does not learn which users exist.
		c, known := a.dir.Credentials(user)
		if known && a.pin.Check(user, c, entry, a.now()) {
			return user, s.play.Play(ctx, tone.Accept.Source(), 0)
		}
		if err := s.play.Play(ctx, tone.Reorder.Source(), a.failTime); err != nil {
			return "", err
		}
	}
	return "", nil
}

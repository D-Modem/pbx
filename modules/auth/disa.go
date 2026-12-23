package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// The limits of the number that a DISA caller dials.
const (
	maxNumber   = 32               // the most digits
	dialTimeout = 10 * time.Second // the dial tone before the first digit
	digitWait   = 4 * time.Second  // the time after the last digit
)

// disaDial is the dial tone of DISA: the tone of the country, for at
// most dialTimeout.
var disaDial = tone.Tone{Freqs: tone.Dial.Freqs, Level: tone.Dial.Level, On: dialTimeout, Count: 1}

// disa is app.disa: Direct Inward System Access. A caller from outside
// logs in with a PIN, hears dial tone, and dials a number as the user
// that logged in, in the context of args[0]. The number ends with "#"
// or a pause of 4 seconds.
//
// DISA is a common way to steal calls. Thus:
//
//   - Only the caller numbers of Config.Callers can use it, if set.
//
//   - A caller number that fails the log-in in two calls in one hour
//     is refused for Config.Ban minutes.
//
//   - Each log-in and each failure is in the log.
//
//   - The toll policy of the user applies to the number it dials.
//
//   - args: args[0] is the context of the number. "user=N" asks only
//     for the PIN of user N, for a shared DISA PIN.
func (a *App) disa(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 || args[0] == "" || strings.Contains(args[0], "=") {
		return errors.New("app.disa: no context")
	}
	fixed := ""
	for _, arg := range args[1:] {
		if u, ok := strings.CutPrefix(arg, "user="); ok {
			fixed = u
		}
	}
	from := call.Caller()
	key := from.Trunk + "/" + from.User
	if !a.allowed(from.User) || a.bans.Banned(key) {
		guardLog(a, "app.disa: refused", from)
		return call.Hangup(ctx, causeRejected)
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	s := a.session(ctx, call)
	defer s.keys.Stop() // the next app of the Goto reads the media
	user, err := a.login(ctx, s, fixed)
	if err != nil {
		return err
	}
	if user == "" {
		a.bans.Fail(key)
		guardLog(a, "app.disa: log-in failed", from)
		return call.Hangup(ctx, causeRejected)
	}
	a.bans.Success(key)
	number, err := a.dialled(ctx, s)
	if err != nil {
		return err
	}
	if number == "" {
		return call.Hangup(ctx, 16)
	}
	a.log.Warn("app.disa: call", "user", user, "from", from.User, "trunk", from.Trunk, "number", number)
	return &module.Goto{Context: args[0], Exten: number,
		Caller: &guard.Caller{Authenticated: true, User: user, Context: args[0], Name: from.Name}}
}

// dialled plays dial tone and collects the number. The first digit
// stops the tone. Digits that the caller keyed after the PIN count.
func (a *App) dialled(ctx context.Context, s session) (string, error) {
	first, err := playUntilKey(ctx, s, disaDial.Source())
	if err != nil || first == 0 {
		return "", err
	}
	if first == '#' {
		return "", nil
	}
	rest, err := s.keys.Collect(ctx, maxNumber-1, '#', digitWait, digitWait)
	if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
		return "", err
	}
	return string(first) + rest, nil
}

// playUntilKey plays a sound until the caller presses a key. It
// returns the key, or 0 if the sound ended first.
func playUntilKey(ctx context.Context, s session, src tone.Source) (byte, error) {
	pctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- s.play.Play(pctx, src, 0) }()
	select {
	case k := <-s.keys.Keys():
		stop()
		<-done
		return k, nil
	case err := <-done:
		if err != nil {
			return 0, err
		}
		// The tone ended: a key that came at the same time still counts.
		select {
		case k := <-s.keys.Keys():
			return k, nil
		default:
			return 0, nil
		}
	}
}

// allowed tells if a caller number can use app.disa.
func (a *App) allowed(number string) bool {
	if len(a.cfg.Callers) == 0 {
		return true
	}
	for _, p := range a.cfg.Callers {
		if strings.HasPrefix(number, p) {
			return true
		}
	}
	return false
}

// guardLog logs a refused or failed DISA call as a warning.
func guardLog(a *App, msg string, from guard.Caller) {
	a.log.Warn(msg, "from", from.User, "trunk", from.Trunk)
}

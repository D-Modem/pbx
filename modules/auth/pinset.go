package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// Pinset is one PIN set of app.pinset: the PINs that let a call use a
// route, each with the account code that the call record gets.
type Pinset struct {
	// Pins are the PINs, each with its account code, for example
	// {"4821": "sales"}. An empty account code is the name of the set.
	Pins map[string]string `json:"pins"`
	// Codes accepts any entry of digits as the account code, with no
	// check (a client code for billing). Pins must then be empty.
	Codes bool `json:"codes"`
}

// check checks the sets of the configuration.
func checkPinsets(sets map[string]Pinset) error {
	for name, s := range sets {
		switch {
		case s.Codes && len(s.Pins) > 0:
			return fmt.Errorf("app.pinset: set %q has \"codes\" and \"pins\"", name)
		case !s.Codes && len(s.Pins) == 0:
			return fmt.Errorf("app.pinset: set %q has no PINs", name)
		}
		for p := range s.Pins {
			if p == "" || strings.Trim(p, "0123456789") != "" || len(p) > maxKeys {
				return fmt.Errorf("app.pinset: set %q: a PIN must be 1 to %d digits", name, maxKeys)
			}
		}
	}
	return nil
}

// match returns the account code of a PIN, and if the PIN is in the
// set. It compares each PIN in constant time, so that the time does not
// tell how much of a PIN is correct.
//
//   - name: the name of the set, the default account code.
func (s Pinset) match(name, entry string) (string, bool) {
	if s.Codes {
		return entry, entry != "" && strings.Trim(entry, "0123456789") == ""
	}
	account, found := "", false
	for p, acc := range s.Pins {
		if subtle.ConstantTimeCompare([]byte(p), []byte(entry)) == 1 {
			account, found = acc, true
		}
	}
	if found && account == "" {
		account = name
	}
	return account, found
}

// pinset is app.pinset. It asks for a PIN of a set before a call can
// use a route, and puts the account code of the PIN in the call record.
// A beep asks for the PIN, which ends with "#". On success, three short
// tones play and the call goes to the same number in the context of
// args[1]. After Tries failures, the call hangs up with cause 21. A
// caller that fails in two calls in one hour is refused for Ban
// minutes.
//
//   - args: args[0] is the name of the set, args[1] the context after
//     the PIN.
func (a *App) pinset(ctx context.Context, call module.Call, args []string) error {
	if len(args) < 2 || args[1] == "" {
		return errors.New("app.pinset: the arguments are the set and the context")
	}
	set, ok := a.cfg.Sets[args[0]]
	if !ok {
		return fmt.Errorf("app.pinset: unknown set %q", args[0])
	}
	from := call.Caller()
	key := "pinset:" + from.User + "@" + from.Trunk
	if a.bans.Banned(key) {
		a.log.Warn("app.pinset: refused, too many failures", "caller", from.User, "set", args[0])
		return call.Hangup(ctx, causeRejected)
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	s := a.session(ctx, call)
	defer s.keys.Stop() // the next app of the Goto reads the media
	for range a.cfg.Tries {
		s.keys.Flush()
		if err := s.play.Play(ctx, beeps(1), 0); err != nil {
			return err
		}
		entry, err := s.keys.Collect(ctx, maxKeys, '#', a.wait, between)
		if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
			return err
		}
		if account, ok := set.match(args[0], entry); ok {
			a.bans.Success(key)
			module.NotesFrom(ctx).SetAccount(account)
			a.log.Info("app.pinset: PIN accepted", "caller", from.User, "set", args[0], "account", account)
			if err := s.play.Play(ctx, tone.Accept.Source(), 0); err != nil {
				return err
			}
			return &module.Goto{Context: args[1]}
		}
		if err := s.play.Play(ctx, tone.Reorder.Source(), a.failTime); err != nil {
			return err
		}
	}
	a.bans.Fail(key)
	a.log.Warn("app.pinset: wrong PIN", "caller", from.User, "set", args[0])
	return call.Hangup(ctx, causeRejected)
}

// Package features has the apps of the feature codes that users dial
// on their phones:
//
//   - app.features: turns do not disturb on and off, and sets call
//     forwarding (module.Features)
//   - app.pickup: answers a call that rings another phone
//     (module.Pickup)
//
// The routes select the codes, for example "*78" for app.features
// "dnd-on". The default codes are in docs/features.md.
package features

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

func init() {
	module.RegisterApp("app.features", provisionFeatures)
	module.RegisterApp("app.pickup", provisionPickup)
}

// Q.850 cause codes of the apps.
const (
	causeNotAllowed = 21 // call rejected: the caller did not log in
	causeNothing    = 18 // no user responding: no call to pick up
)

// settings are what app.features takes from the host.
type settings struct {
	features module.Features
	speaker  module.Speaker // nil: a tone only
	log      *slog.Logger
}

// provisionFeatures makes the run function of app.features.
func provisionFeatures(host module.Host) (module.RunFunc, error) {
	f, ok := host.(module.Features)
	if !ok {
		return nil, errors.New("app.features: the host keeps no user settings")
	}
	s := &settings{features: f, log: host.Logger()}
	s.speaker, _ = host.(module.Speaker)
	return s.run, nil
}

// run is app.features. It changes a setting of the caller, says the new
// setting, and hangs up. Only a caller that logged in can change its
// settings.
//
//   - args: args[0] is the action. "dnd" turns do not disturb on or
//     off; "dnd-on" and "dnd-off" set it. "forward", "forward-busy" and
//     "forward-noanswer" set the forward number in args[1], for example
//     "${EXTEN:3}". An empty number turns that forward off.
//     "forward-off" turns off all forwards.
func (s *settings) run(ctx context.Context, call module.Call, args []string) error {
	caller := call.Caller()
	if !caller.Authenticated {
		return call.Hangup(ctx, causeNotAllowed)
	}
	if len(args) == 0 {
		return errors.New("app.features: no action")
	}
	user := caller.User
	f, err := s.features.UserFeatures(ctx, user)
	if err != nil {
		return err
	}
	number := ""
	if len(args) > 1 {
		number = args[1]
	}
	var said string
	switch args[0] {
	case "dnd":
		f.DND = !f.DND
		said = onOff("Do not disturb", f.DND)
	case "dnd-on", "dnd-off":
		f.DND = args[0] == "dnd-on"
		said = onOff("Do not disturb", f.DND)
	case "forward":
		f.ForwardAll, said = number, forwardText("All calls", number)
	case "forward-busy":
		f.ForwardBusy, said = number, forwardText("Calls when you are busy", number)
	case "forward-noanswer":
		f.ForwardNoAnswer, said = number, forwardText("Calls that you do not answer", number)
	case "forward-off":
		f.ForwardAll, f.ForwardBusy, f.ForwardNoAnswer = "", "", ""
		said = "Call forwarding is off."
	default:
		return fmt.Errorf("app.features: the action %q is not known", args[0])
	}
	if err := s.features.SetUserFeatures(ctx, user, f); err != nil {
		return err
	}
	s.log.Info("features: changed", "user", user, "action", args[0], "number", number)
	return s.confirm(ctx, call, said)
}

// onOff returns "<name> is on." or "<name> is off.".
func onOff(name string, on bool) string {
	if on {
		return name + " is on."
	}
	return name + " is off."
}

// forwardText says where a kind of call goes now.
func forwardText(kind, number string) string {
	if number == "" {
		return kind + " ring your phone."
	}
	return kind + " go to " + prompt.Digits(number) + "."
}

// confirm answers the call, plays the accept tone and says the text.
// With no speech engine, the tone is the only answer.
func (s *settings) confirm(ctx context.Context, call module.Call, text string) error {
	if err := call.Answer(ctx); err != nil {
		return err
	}
	src := tone.Concat(tone.Silence(300*time.Millisecond), tone.Accept.Source())
	if s.speaker != nil {
		switch speech, err := prompt.Speak(ctx, s.speaker, text); {
		case err == nil:
			src = tone.Concat(src, tone.Silence(300*time.Millisecond), speech)
		case !errors.Is(err, module.ErrNoSpeech):
			s.log.Warn("features: speech", "err", err)
		}
	}
	return play(ctx, call.Media(), tone.Concat(src, tone.Silence(500*time.Millisecond)))
}

// play sends a sound to a call in real time. A test replaces it.
var play = func(ctx context.Context, ep media.Endpoint, src tone.Source) error {
	return tone.NewPlayer(ep).Play(ctx, src, 0)
}

// provisionPickup makes the run function of app.pickup.
func provisionPickup(host module.Host) (module.RunFunc, error) {
	p, ok := host.(module.Pickup)
	if !ok {
		return nil, errors.New("app.pickup: the host has no call pickup")
	}
	return func(ctx context.Context, call module.Call, args []string) error { return pickup(ctx, p, call, args) }, nil
}

// pickup is app.pickup. It answers a ringing call and stays until that
// call ends. Only a caller that logged in can pick up.
//
//   - args: args[0], if given, is the user that rings, for example
//     "${EXTEN:2}" for "**201" (directed pickup). With no user, the app
//     picks up the call that has rung for the longest time.
func pickup(ctx context.Context, p module.Pickup, call module.Call, args []string) error {
	if !call.Caller().Authenticated {
		return call.Hangup(ctx, causeNotAllowed)
	}
	user := ""
	if len(args) > 0 {
		user = args[0]
	}
	released := make(chan error, 1)
	if !p.Pick(user, module.Handoff{Call: call, Release: func(err error) { released <- err }}) {
		return call.Hangup(ctx, causeNothing)
	}
	select {
	case err := <-released:
		if errors.Is(err, module.ErrNotPicked) {
			return call.Hangup(ctx, causeNothing) // the call stopped ringing first
		}
		return err
	case <-ctx.Done():
		return ctx.Err() // the phone that picked up hung up
	}
}

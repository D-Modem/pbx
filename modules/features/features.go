// Package features has the apps of the feature codes that users dial
// on their phones:
//
//   - app.features: changes the call settings of the caller, for
//     example do not disturb, call forwarding, speed dial and the block
//     list (module.Features), and starts calls: call return, redial
//     and speed dial (module.CallHistory)
//   - app.pickup: answers a call that rings another phone
//     (module.Pickup)
//   - app.trace: marks the last call that the caller answered as a
//     malicious call (module.CallTrace)
//
// The routes select the codes, for example "*78" for app.features
// "dnd-on". The default codes are in docs/features.md.
package features

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

func init() {
	module.RegisterApp("app.features", provisionFeatures)
	module.RegisterApp("app.pickup", provisionPickup)
	module.RegisterApp("app.trace", provisionTrace)
}

// Q.850 cause codes of the apps.
const (
	causeNotAllowed = 21 // call rejected: the caller did not log in
	causeNothing    = 18 // no user responding: no call to pick up
)

// settings are what app.features takes from the host.
type settings struct {
	features module.Features
	history  module.CallHistory // nil: no call return, redial or block of the last caller
	speaker  module.Speaker     // nil: a tone only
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
	s.history, _ = host.(module.CallHistory)
	return s.run, nil
}

// run is app.features. It changes a setting of the caller, says the new
// setting, and hangs up, or it starts a call for the caller. Only a
// caller that logged in can use it.
//
//   - args: args[0] is the action and args[1] the number, if the
//     action takes one. The settings: "dnd", "dnd-on", "dnd-off",
//     "forward", "forward-busy", "forward-noanswer", "forward-off",
//     "anon-reject-on", "anon-reject-off", "callwaiting",
//     "callwaiting-on", "callwaiting-off", "followme", "privacy",
//     "block-last", "block", "unblock", "unblock-all" and "speed-set".
//     The calls: "callreturn", "redial", "speed", "hide", "show" and
//     "nowait". "whoami" says the number of the caller. The actions
//     are in docs/features.md.
func (s *settings) run(ctx context.Context, call module.Call, args []string) error {
	caller := call.Caller()
	if !caller.Authenticated || caller.Trunk != "" {
		return call.Hangup(ctx, causeNotAllowed)
	}
	if len(args) == 0 {
		return errors.New("app.features: no action")
	}
	action, number := args[0], ""
	if len(args) > 1 {
		number = args[1]
	}
	if done, err := s.callAction(ctx, call, action, number); done {
		return err
	}
	user := caller.User
	f, err := s.features.UserFeatures(ctx, user)
	if err != nil {
		return err
	}
	said, err := s.change(&f, user, action, number)
	if err != nil {
		return err
	}
	if said == "" {
		return s.confirm(ctx, call, "No change.") // nothing to change, for example no last caller
	}
	if err := s.features.SetUserFeatures(ctx, user, f); err != nil {
		return err
	}
	s.log.Info("features: changed", "user", user, "action", action, "number", number)
	return s.confirm(ctx, call, said)
}

// change applies a setting action to the settings of a user.
//
//   - f: the settings; change changes them.
//   - user: the user.
//   - action, number: the action and its number.
//
// It returns the text that tells the new setting, or "" if nothing
// changes.
func (s *settings) change(f *module.UserFeatures, user, action, number string) (string, error) {
	switch action {
	case "dnd":
		f.DND = !f.DND
		return onOff("Do not disturb", f.DND), nil
	case "dnd-on", "dnd-off":
		f.DND = action == "dnd-on"
		return onOff("Do not disturb", f.DND), nil
	case "forward":
		f.ForwardAll = number
		return forwardText("All calls", number), nil
	case "forward-busy":
		f.ForwardBusy = number
		return forwardText("Calls when you are busy", number), nil
	case "forward-noanswer":
		f.ForwardNoAnswer = number
		return forwardText("Calls that you do not answer", number), nil
	case "forward-off":
		f.ForwardAll, f.ForwardBusy, f.ForwardNoAnswer = "", "", ""
		return "Call forwarding is off.", nil
	case "anon-reject-on", "anon-reject-off":
		f.RejectAnonymous = action == "anon-reject-on"
		return onOff("The rejection of calls with no caller ID", f.RejectAnonymous), nil
	case "callwaiting", "callwaiting-on", "callwaiting-off":
		f.CallWaitingOff = action == "callwaiting-off" || (action == "callwaiting" && !f.CallWaitingOff)
		return onOff("Call waiting", !f.CallWaitingOff), nil
	case "followme":
		f.FollowMeOff = !f.FollowMeOff
		return onOff("Follow me", !f.FollowMeOff), nil
	case "filter", "filter-on", "filter-off":
		f.FilterOff = action == "filter-off" || (action == "filter" && !f.FilterOff)
		return onOff("The call filter", !f.FilterOff), nil
	case "privacy":
		f.HideCallerID = !f.HideCallerID
		if f.HideCallerID {
			return "Your calls do not show your number.", nil
		}
		return "Your calls show your number.", nil
	case "block-last":
		if number = s.lastCaller(user); number == "" {
			return "", nil
		}
		fallthrough
	case "block":
		if number == "" || module.Anonymous(number) || f.Blocks(number) {
			return "", nil
		}
		if len(f.Blocked) >= maxBlocked {
			return "Your block list is full.", nil
		}
		f.Blocked = append(f.Blocked, number)
		return "Calls from " + prompt.Digits(number) + " are blocked.", nil
	case "unblock":
		n := len(f.Blocked)
		f.Blocked = slices.DeleteFunc(f.Blocked, func(b string) bool {
			return (module.UserFeatures{Blocked: []string{b}}).Blocks(number)
		})
		if len(f.Blocked) == n {
			return "", nil
		}
		return "Calls from " + prompt.Digits(number) + " ring your phone.", nil
	case "unblock-all":
		f.Blocked = nil
		return "Your block list is empty.", nil
	case "speed-set":
		// The first digit is the key, the rest is the number; no
		// number clears the key.
		if number == "" || number[0] < '0' || number[0] > '9' {
			return "", nil
		}
		key := int(number[0] - '0')
		f.SpeedDial[key] = number[1:]
		if number[1:] == "" {
			return "Speed dial key " + number[:1] + " is empty.", nil
		}
		return "Speed dial key " + number[:1] + " calls " + prompt.Digits(number[1:]) + ".", nil
	}
	return "", fmt.Errorf("app.features: the action %q is not known", action)
}

// maxBlocked is the most numbers on the block list of one user.
const maxBlocked = 100

// lastCaller returns the caller ID of the last call that rang a user,
// or "" if there is none or it shows no number.
func (s *settings) lastCaller(user string) string {
	if s.history == nil {
		return ""
	}
	rec, ok := s.history.LastCaller(user)
	if !ok || module.Anonymous(rec.Src) {
		return ""
	}
	return rec.Src
}

// callAction runs an action that starts a call or only speaks. done is
// false for a setting action.
//
//   - action, number: the action and its number.
func (s *settings) callAction(ctx context.Context, call module.Call, action, number string) (done bool, err error) {
	user := call.Caller().User
	notes := module.NotesFrom(ctx)
	switch action {
	case "callreturn":
		return true, s.dialOrSay(ctx, call, s.lastCaller(user), "There is no number to call back.")
	case "redial":
		last := ""
		if s.history != nil {
			last, _ = s.history.LastDialled(user)
		}
		return true, s.dialOrSay(ctx, call, last, "There is no number to dial again.")
	case "speed":
		f, err := s.features.UserFeatures(ctx, user)
		if err != nil {
			return true, err
		}
		n := ""
		if len(number) == 1 && number[0] >= '0' && number[0] <= '9' {
			n = f.SpeedDial[number[0]-'0']
		}
		return true, s.dialOrSay(ctx, call, n, "This speed dial key has no number.")
	case "hide", "show":
		notes.SetPrivacy(action == "hide")
		return true, s.dialOrSay(ctx, call, number, "No number.")
	case "nowait":
		notes.SetNoWait()
		return true, s.dialOrSay(ctx, call, number, "No number.")
	case "whoami":
		text := "Your number is " + prompt.Digits(user) + "."
		if name := call.Caller().Name; name != "" {
			text = "Your name is " + name + ". " + text
		}
		return true, s.confirm(ctx, call, text)
	}
	return false, nil
}

// dialOrSay sends the call to a number through the context of the
// caller, as if the caller dialled it. With no number, it says a text.
//
//   - number: the number to dial; "" for none.
//   - none: the text when there is no number.
func (s *settings) dialOrSay(ctx context.Context, call module.Call, number, none string) error {
	if number == "" {
		return s.confirm(ctx, call, none)
	}
	return &module.Goto{Exten: number}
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

// PickupConfig is the configuration of app.pickup.
type PickupConfig struct {
	// Groups are the pickup groups: the name of each group and its
	// users, for example {"sales": ["201", "202"]}. With groups, a user
	// picks up only the calls that ring the users of its own groups.
	Groups map[string][]string `json:"groups"`
}

// pickupApp is app.pickup with its configuration.
type pickupApp struct {
	p      module.Pickup
	groups map[string][]string
	// mates holds, for each user in a group, the users of all its
	// groups.
	mates map[string][]string
}

// provisionPickup makes the run function of app.pickup.
func provisionPickup(host module.Host) (module.RunFunc, error) {
	p, ok := host.(module.Pickup)
	if !ok {
		return nil, errors.New("app.pickup: the host has no call pickup")
	}
	var cfg PickupConfig
	if err := host.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("app.pickup: %w", err)
	}
	a := &pickupApp{p: p, groups: cfg.Groups, mates: map[string][]string{}}
	for name, users := range cfg.Groups {
		if len(users) == 0 {
			return nil, fmt.Errorf("app.pickup: group %q has no users", name)
		}
		for _, u := range users {
			a.mates[u] = append(a.mates[u], users...)
		}
	}
	return a.run, nil
}

// run is app.pickup. It answers a ringing call and stays until that
// call ends. Only a caller that logged in can pick up.
//
//   - args: with no argument, the app picks up the call that has rung
//     for the longest time. With pickup groups, that call must ring a
//     user of a group of the caller. "group=name" picks up a call that
//     rings a user of the group "name". Another argument is the user
//     that rings, for example "${EXTEN:2}" for "**201" (directed
//     pickup).
func (a *pickupApp) run(ctx context.Context, call module.Call, args []string) error {
	caller := call.Caller()
	if !caller.Authenticated {
		return call.Hangup(ctx, causeNotAllowed)
	}
	released := make(chan error, 1)
	h := module.Handoff{Call: call, Release: func(err error) { released <- err }}
	var picked bool
	switch {
	case len(args) > 0 && strings.HasPrefix(args[0], "group="):
		users, ok := a.groups[strings.TrimPrefix(args[0], "group=")]
		picked = ok && a.p.PickAny(users, h)
	case len(args) > 0 && args[0] != "":
		picked = a.p.Pick(args[0], h)
	case len(a.groups) == 0:
		picked = a.p.Pick("", h)
	default:
		users := a.mates[caller.User]
		picked = len(users) > 0 && a.p.PickAny(users, h)
	}
	if !picked {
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

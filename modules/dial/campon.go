package dial

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// The limits of a camp-on (call back when busy). Tests change them.
var (
	camponExpire = 30 * time.Minute // the longest wait for the free line
	camponPoll   = 3 * time.Second  // the time between two checks of the line
	camponRing   = 30 * time.Second // the ring time of the call back
	camponAsk    = 5 * time.Second  // the wait for the key
	camponMax    = 3                // the most camp-ons of one caller
	camponTexts  = struct{ ask, ok, back string }{
		ask:  "The extension %s is %s. To get a call back when it is free, press 1.",
		ok:   "You will get a call back when the extension is free. Goodbye.",
		back: "The extension %s is free now. One moment.",
	}
)

// campons are the camp-ons that wait, by the caller.
type campons struct {
	mu   sync.Mutex
	wait map[string]map[string]bool // the caller, then the target user
}

// add adds a camp-on, and tells false if the caller has it already or
// has camponMax.
func (c *campons) add(caller, target string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wait == nil {
		c.wait = map[string]map[string]bool{}
	}
	t := c.wait[caller]
	if t[target] || len(t) >= camponMax {
		return false
	}
	if t == nil {
		t = map[string]bool{}
		c.wait[caller] = t
	}
	t[target] = true
	return true
}

// remove removes a camp-on.
func (c *campons) remove(caller, target string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.wait[caller], target)
	if len(c.wait[caller]) == 0 {
		delete(c.wait, caller)
	}
}

// offerCampOn offers a call back to a caller whose call to one local
// user got busy or no answer (option "campon"). It tells if the caller
// took the offer: then the call is hung up. Else the call is answered
// and goes on, for example to voicemail.
//
//   - user: the local user that was called, for example "201".
//   - cause: the cause of the call: busy or no answer.
func (a *App) offerCampOn(ctx context.Context, call module.Call, user string, cause int) bool {
	ls, ok := a.sw.(module.LineState)
	c := call.Caller()
	if !ok || !c.Authenticated || c.Trunk != "" || c.User == "" || c.User == user {
		return false // only a local user gets a call back
	}
	if call.Answer(ctx) != nil {
		return false
	}
	state := "busy"
	if cause != causeBusy {
		state = "not answering"
	}
	keys := dtmf.NewReader(ctx, call.Media())
	src, err := a.intro(ctx, "", fmt.Sprintf(camponTexts.ask, prompt.Digits(user), state))
	var got string
	if err == nil {
		got, _ = prompt.Ask(ctx, tone.NewPlayer(call.Media()), keys, src, prompt.Entry{Max: 1, Wait: camponAsk})
	}
	keys.Stop()
	if got != "1" || !a.campons.add(c.User, user) {
		return false // the call goes on, for example to voicemail
	}
	a.say(ctx, call, camponTexts.ok)
	call.Hangup(ctx, 16)
	a.log.Info("dial: camp-on", "caller", c.User, "target", user, "cause", cause)
	a.running.Go(func() {
		defer a.campons.remove(c.User, user)
		a.campOn(a.base, ls, c, user, cause == causeBusy)
	})
	return true
}

// campOn waits until the line of a user is free, then calls the
// caller back and, when the caller answers, routes the call to the
// user. A busy user is free when its call ends. A user that did not
// answer is free after its next call. The caller must be free too.
//
//   - busy: the user was busy; false for no answer.
func (a *App) campOn(ctx context.Context, ls module.LineState, caller guard.Caller, user string, busy bool) {
	ctx, cancel := context.WithTimeout(ctx, camponExpire)
	defer cancel()
	seen := busy // the user had a call since the camp-on
	for {
		if sleep(ctx, camponPoll) != nil {
			a.log.Info("dial: camp-on expired", "caller", caller.User, "target", user)
			return
		}
		inCall := ls.InCall(user)
		seen = seen || inCall
		if !seen || inCall || ls.InCall(caller.User) {
			continue
		}
		if a.callBack(ctx, caller, user) {
			return
		}
	}
}

// callBack rings the caller of a camp-on and, when the caller
// answers, routes the call to the user as if the caller dialled it.
// It tells false if the caller did not answer.
func (a *App) callBack(ctx context.Context, caller guard.Caller, user string) bool {
	if a.router == nil {
		return true // no dialplan: nothing to do
	}
	rctx, stop := context.WithTimeout(ctx, camponRing)
	leg, err := a.sw.Dial(rctx, "sip:"+caller.User, module.DialOptions{Caller: caller, From: user,
		Formats: []media.Format{media.G711u20, media.G711a20}, Mode: media.ModeVoice})
	stop()
	if err != nil {
		a.log.Info("dial: camp-on: the caller did not answer", "caller", caller.User, "err", err)
		return false
	}
	lc := &legCall{side: newSide(leg, nil), caller: caller}
	defer lc.side.end(ctx)
	a.say(ctx, lc, fmt.Sprintf(camponTexts.back, prompt.Digits(user)))
	a.log.Info("dial: camp-on: call back", "caller", caller.User, "target", user)
	if err := a.router.Route(ctx, lc, user); err != nil && ctx.Err() == nil {
		a.log.Info("dial: camp-on route", "caller", caller.User, "target", user, "err", err)
	}
	return true
}

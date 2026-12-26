package dial

import (
	"context"
	"fmt"
	"strings"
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
	camponTexts  = struct{ ask, ok, back, failed string }{
		ask:    "The %s is %s. To get a call back when it is free, press 1.",
		ok:     "You will get a call back when the line is free. Goodbye.",
		back:   "The %s is free now. One moment.",
		failed: "The call did not connect. Goodbye.",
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

// campTarget is what a camp-on waits for: a local user, or a number
// on a trunk that offers call completion.
type campTarget interface {
	// key returns the name of the target in the camp-ons of a caller.
	key() string
	// spoken returns the words for the target, for example
	// "extension 2 0 2".
	spoken() string
	// free returns nil when the target is free, or the error that
	// ends the camp-on.
	free(ctx context.Context) error
	// connect connects the caller, who answered the call back, to the
	// target.
	connect(ctx context.Context, lc *legCall)
	// again tells if the camp-on waits again when the caller does not
	// answer the call back.
	again() bool
}

// userTarget is a local user. It is free when its call ends; a user
// that did not answer is free after its next call.
type userTarget struct {
	a    *App
	ls   module.LineState
	user string
	seen bool // the user had a call since the camp-on
}

func (t *userTarget) key() string    { return t.user }
func (t *userTarget) spoken() string { return "extension " + prompt.Digits(t.user) }
func (t *userTarget) again() bool    { return true }

// free polls the line of the user.
func (t *userTarget) free(ctx context.Context) error {
	for {
		if err := sleep(ctx, camponPoll); err != nil {
			return err
		}
		inCall := t.ls.InCall(t.user)
		t.seen = t.seen || inCall
		if t.seen && !inCall {
			return nil
		}
	}
}

// connect routes the call to the user as if the caller dialled it.
func (t *userTarget) connect(ctx context.Context, lc *legCall) {
	if err := t.a.router.Route(ctx, lc, t.user); err != nil && ctx.Err() == nil {
		t.a.log.Info("dial: camp-on route", "caller", lc.caller.User, "target", t.user, "err", err)
	}
}

// trunkTarget is a number on a trunk that offers call completion (CCBS,
// CCNR). The far network tells when the number is free.
type trunkTarget struct {
	a      *App
	cc     module.Completion
	number string
	opts   options
}

func (t *trunkTarget) key() string                    { return t.number }
func (t *trunkTarget) spoken() string                 { return "number " + prompt.Digits(t.number) }
func (t *trunkTarget) free(ctx context.Context) error { return t.cc.Wait(ctx) }

// again is false: the far network gives one recall only.
func (t *trunkTarget) again() bool { return false }

// connect calls the number again and bridges it to the caller.
func (t *trunkTarget) connect(ctx context.Context, lc *legCall) {
	defer t.cc.Cancel()
	rctx, stop := context.WithTimeout(ctx, t.opts.ring)
	leg, err := t.cc.Recall(rctx, lc.Offered())
	stop()
	if err != nil {
		t.a.log.Info("dial: call completion: the recall failed", "caller", lc.caller.User, "number", t.number, "err", err)
		t.a.say(ctx, lc, camponTexts.failed)
		return
	}
	if err := t.a.bridge(ctx, lc, legPeer{Leg: leg, target: t.number}, t.opts); err != nil && ctx.Err() == nil {
		t.a.log.Info("dial: call completion bridge", "caller", lc.caller.User, "number", t.number, "err", err)
	}
}

// campTargetOf returns the target of a camp-on for a call that got
// busy or no answer, or nil if the call cannot have one.
//
//   - user: the local user of a call to one user, or "".
//   - cc: the call completion offer of a trunk, or nil.
//   - target: the dial target, for example "sip:5551234@pstn".
//   - cause: the cause of the call.
func (a *App) campTargetOf(user string, cc module.Completion, target string, cause int, opts options) campTarget {
	ls, ok := a.sw.(module.LineState)
	switch {
	case !ok:
		return nil
	case user != "":
		return &userTarget{a: a, ls: ls, user: user, seen: cause == causeBusy}
	case cc != nil && cc.NoAnswer() == noAnswer(cause):
		number, _, _ := strings.Cut(target[strings.Index(target, ":")+1:], "@")
		return &trunkTarget{a: a, cc: cc, number: number, opts: opts}
	}
	return nil
}

// offerCampOn offers a call back to a caller whose call got busy or no
// answer (option "campon"). It tells if the caller took the offer: then
// the call is hung up. Else the call is answered and goes on, for
// example to voicemail.
//
//   - t: the target of the call.
//   - cause: the cause of the call: busy or no answer.
func (a *App) offerCampOn(ctx context.Context, call module.Call, t campTarget, cause int) bool {
	ls := a.sw.(module.LineState)
	c := call.Caller()
	if !c.Authenticated || c.Trunk != "" || c.User == "" || c.User == t.key() {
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
	src, err := a.intro(ctx, "", fmt.Sprintf(camponTexts.ask, t.spoken(), state))
	var got string
	if err == nil {
		got, _ = prompt.Ask(ctx, tone.NewPlayer(call.Media()), keys, src, prompt.Entry{Max: 1, Wait: camponAsk})
	}
	keys.Stop()
	if got != "1" || !a.campons.add(c.User, t.key()) {
		return false // the call goes on, for example to voicemail
	}
	a.say(ctx, call, camponTexts.ok)
	call.Hangup(ctx, 16)
	a.log.Info("dial: camp-on", "caller", c.User, "target", t.key(), "cause", cause)
	a.running.Go(func() {
		defer a.campons.remove(c.User, t.key())
		a.campOn(a.base, ls, c, t)
	})
	return true
}

// campOn waits until the target is free, then calls the caller back
// and, when the caller answers, connects the call to the target. The
// caller must be free too.
func (a *App) campOn(ctx context.Context, ls module.LineState, caller guard.Caller, t campTarget) {
	ctx, cancel := context.WithTimeout(ctx, camponExpire)
	defer cancel()
	for {
		if err := t.free(ctx); err != nil {
			a.log.Info("dial: camp-on ended", "caller", caller.User, "target", t.key(), "err", err)
			return
		}
		for ls.InCall(caller.User) {
			if sleep(ctx, camponPoll) != nil {
				return
			}
		}
		if a.callBack(ctx, caller, t) || !t.again() {
			return
		}
	}
}

// callBack rings the caller of a camp-on and, when the caller
// answers, connects the call to the target. It tells false if the
// caller did not answer.
func (a *App) callBack(ctx context.Context, caller guard.Caller, t campTarget) bool {
	if a.router == nil {
		return true // no dialplan: nothing to do
	}
	rctx, stop := context.WithTimeout(ctx, camponRing)
	leg, err := a.sw.Dial(rctx, "sip:"+caller.User, module.DialOptions{Caller: caller, From: t.key(),
		Formats: []media.Format{media.G711u20, media.G711a20}, Mode: media.ModeVoice})
	stop()
	if err != nil {
		a.log.Info("dial: camp-on: the caller did not answer", "caller", caller.User, "err", err)
		return false
	}
	lc := &legCall{side: newSide(leg, nil), caller: caller}
	defer lc.side.end(ctx)
	a.say(ctx, lc, fmt.Sprintf(camponTexts.back, t.spoken()))
	a.log.Info("dial: camp-on: call back", "caller", caller.User, "target", t.key())
	t.connect(ctx, lc)
	return true
}

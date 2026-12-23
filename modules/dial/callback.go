package dial

import (
	"context"
	"errors"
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

// CallbackConfig is the queue callback of a queue: a waiting caller
// presses a key, hangs up, and keeps the place in the queue. When the
// place comes and a member is free, D-PBX calls the caller back, and
// the caller waits for the next member as the first caller.
type CallbackConfig struct {
	// Key is the key that asks for a callback; default "1".
	Key string `json:"key"`
	// Target is the dial target of the callback. "{number}" is the
	// number of the caller and "{trunk}" the trunk of the call. The
	// default is "sip:{number}@{trunk}" for a call from a trunk, and
	// "sip:{number}" for a call from a user.
	Target string `json:"target"`
	// Caller is the user that the callbacks come from, for the toll
	// policy and the caller ID. It is necessary.
	Caller string `json:"caller"`
	// Prompt is said to each caller before the music; empty for the
	// default text.
	Prompt string `json:"prompt"`
	// Tries is how many times D-PBX calls back; default 3.
	Tries int `json:"tries"`
	// Ring is the seconds that the phone of the caller rings for one
	// try; default 30.
	Ring int `json:"ring"`
	// Retry is the seconds between two tries; default 60.
	Retry int `json:"retry"`
	// Expire is the seconds that a callback keeps its place; default
	// 3600.
	Expire int `json:"expire"`
}

// The texts of the queue callback.
const (
	callbackPrompt   = "Press %s at any time to hang up and get a call back. You keep your place in the queue."
	callbackConfirm  = "We will call you back at %s. Goodbye."
	callbackNoNumber = "Sorry, we do not have your number. Please stay on the line."
	callbackHello    = "This is your call back. Please hold for the next agent."
)

// validate checks the callback configuration and sets the defaults.
func (c *CallbackConfig) validate() error {
	if c.Key == "" {
		c.Key = "1"
	}
	if len(c.Key) != 1 || !strings.Contains("0123456789*#", c.Key) {
		return fmt.Errorf("callback: the key %q is not one key", c.Key)
	}
	if c.Caller == "" {
		return errors.New("callback: \"caller\" is necessary")
	}
	if c.Prompt == "" {
		c.Prompt = fmt.Sprintf(callbackPrompt, c.Key)
	}
	for _, v := range []struct {
		p   *int
		def int
	}{{&c.Tries, 3}, {&c.Ring, 30}, {&c.Retry, 60}, {&c.Expire, 3600}} {
		if *v.p < 0 {
			return errors.New("callback: a negative number")
		}
		if *v.p == 0 {
			*v.p = v.def
		}
	}
	return nil
}

// target returns the dial target to call a caller back, or "" if the
// caller has no number that D-PBX can call.
func (c *CallbackConfig) target(caller guard.Caller) string {
	n := caller.User
	if len(n) < 2 || strings.Trim(n, "+0123456789") != "" {
		return ""
	}
	t := c.Target
	switch {
	case t != "":
	case caller.Trunk != "":
		t = "sip:{number}@{trunk}"
	default:
		t = "sip:{number}"
	}
	return strings.NewReplacer("{number}", n, "{trunk}", caller.Trunk).Replace(t)
}

// say says a text on a call, or beeps with no speech engine. An error
// only stops the text: the caller still waits.
func (a *App) say(ctx context.Context, call module.Call, text string) {
	src := tone.Beep.Source()
	if a.speaker != nil {
		var err error
		if src, err = prompt.SpeakOrBeep(ctx, a.speaker, text, a.log); err != nil {
			return
		}
	}
	tone.NewPlayer(call.Media()).Play(ctx, src, 0)
}

// startCallback hands the place of a caller in a queue to a callback,
// tells the caller, and hangs up. The callback runs after the app
// returns.
//
//   - target: the dial target of the caller.
func (a *App) startCallback(ctx context.Context, call module.Call, q *queue, w *waiter, opts options, target string) error {
	a.say(ctx, call, fmt.Sprintf(callbackConfirm, prompt.Digits(call.Caller().User)))
	a.log.Info("dial: queue callback", "queue", q.name, "target", target)
	go a.callback(context.WithoutCancel(ctx), q, w, opts, target)
	return call.Hangup(ctx, 16)
}

// callback calls a caller back when its place in the queue comes and
// a member is free, and then waits with the caller for a member. It
// takes the place out of the queue at the end.
func (a *App) callback(ctx context.Context, q *queue, w *waiter, opts options, target string) {
	defer q.leave(w)
	cb := q.cfg.Callback
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cb.Expire)*time.Second)
	defer cancel()
	caller := guard.Caller{Authenticated: true, User: cb.Caller}
	for try := range cb.Tries {
		if try > 0 && sleep(ctx, time.Duration(cb.Retry)*time.Second) != nil {
			break
		}
		if !q.waitReady(ctx, w) {
			break
		}
		// The callers after w can take members while its phone rings.
		q.setRinging(w, true)
		rctx, stop := context.WithTimeout(ctx, time.Duration(cb.Ring)*time.Second)
		leg, err := a.sw.Dial(rctx, target, module.DialOptions{Caller: caller, From: cb.Caller,
			Formats: []media.Format{media.G711u20, media.G711a20}, Mode: media.ModeVoice})
		stop()
		q.setRinging(w, false)
		if err != nil {
			a.log.Info("dial: queue callback not answered", "queue", q.name, "target", target, "try", try+1, "err", err)
			continue
		}
		a.inQueue(ctx, q, w, opts, leg, caller, callbackHello)
		return
	}
	a.log.Warn("dial: queue callback failed", "queue", q.name, "target", target)
}

// inQueue greets the person on an outgoing leg and waits in the queue
// with it, as the caller of w, until a member answers. The queue
// callback and the campaigns use it.
//
//   - hello: the text that the person hears first.
//
// It returns the member that took the call; empty if the person hung
// up, or the wait ended, before a member answered.
func (a *App) inQueue(ctx context.Context, q *queue, w *waiter, opts options, leg module.Leg, caller guard.Caller, hello string) string {
	lc := &legCall{side: newSide(leg, nil), caller: caller}
	defer lc.side.end(ctx)
	// The wait ends when the person hangs up: the key reader sees the
	// end of the media. The bridge reads the media after release.
	lctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	keys := dtmf.NewReader(lctx, leg.Media())
	handed := make(chan struct{})
	go func() {
		select {
		case <-keys.Done():
			select {
			case <-handed:
			default:
				cancel() // the person hung up
			}
		case <-handed:
		}
	}()
	release := sync.OnceFunc(func() {
		close(handed)
		keys.Stop()
	})
	defer release()
	if hello != "" {
		a.say(lctx, lc, hello)
	}
	if _, err := a.wait(lctx, lc, q, w, opts, nil, release); err != nil {
		if _, ok := errors.AsType[*module.Goto](err); !ok {
			a.log.Error("dial: queue call", "queue", q.name, "err", err)
		}
	}
	return w.member
}

// sleep waits for d, or returns the error of ctx.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ready tells if the place of w comes: the callers before it have
// members, and a member is free. wake closes at the next change.
func (q *queue) ready(w *waiter) (ok bool, wake <-chan struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, x := range q.waiting {
		if x == w {
			break
		}
		if !x.ringing {
			return false, q.changed
		}
	}
	return len(q.free()) > 0, q.changed
}

// waitReady waits until the place of w comes and a member is free. It
// returns false if ctx ends first.
func (q *queue) waitReady(ctx context.Context, w *waiter) bool {
	for {
		ok, wake := q.ready(w)
		if ok {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-wake:
		case <-time.After(time.Second): // for the end of a wrap-up time
		}
	}
}

// setRinging marks a waiter as ringing or not, and wakes the others.
func (q *queue) setRinging(w *waiter, ringing bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	w.ringing = ringing
	q.signal()
}

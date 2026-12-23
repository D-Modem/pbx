package dial

import (
	"context"
	"errors"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// peer is the other side of a bridge: a leg that answered, or a call
// that picked up.
type peer interface {
	// Media returns the audio of the peer.
	Media() media.Endpoint
	// end releases the peer after the bridge.
	end(ctx context.Context)
}

// legPeer is an outgoing leg that answered.
type legPeer struct{ module.Leg }

// end hangs up the leg.
func (p legPeer) end(ctx context.Context) { p.Hangup(context.WithoutCancel(ctx), 16) }

// handoffPeer is a call that picked up the ringing call. Its own app
// hangs it up after the release.
type handoffPeer struct{ h module.Handoff }

// Media returns the audio of the call that picked up.
func (p handoffPeer) Media() media.Endpoint { return p.h.Call.Media() }

// end gives the call back to its app.
func (p handoffPeer) end(context.Context) { p.h.Release(nil) }

// dialResult is the end of one Dial of a ring step.
type dialResult struct {
	leg module.Leg
	err error
}

// ring rings the targets of one step at the same time, for the ring
// time. A user with do not disturb is busy and does not ring. Another
// phone can pick up the call while it rings.
//
// It returns the first peer that answers, or nil and the Q.850 cause
// of the step: busy if all targets are busy, else the cause of the
// first target that is not busy.
//
//   - call: the incoming call. The legs offer its formats.
//   - targets: the targets of the step, for example "sip:201".
func (a *App) ring(ctx context.Context, call module.Call, targets []string, opts options) (peer, int) {
	var dial, users []string
	for _, t := range targets {
		u := localUser(t)
		if u != "" && a.userFeatures(ctx, u).DND {
			continue // busy
		}
		dial = append(dial, t)
		if u != "" {
			users = append(users, u)
		}
	}
	if len(dial) == 0 {
		return nil, causeBusy
	}
	var picks <-chan module.Handoff
	if a.pickup != nil && len(users) > 0 {
		var done func()
		picks, done = a.pickup.Ringing(users...)
		defer func() {
			done()
			releaseAll(picks)
		}()
	}

	rctx, cancel := context.WithTimeout(ctx, opts.ring)
	defer cancel()
	caller := call.Caller()
	dopts := module.DialOptions{Caller: caller, From: caller.User, Formats: call.Offered(), Mode: opts.mode}
	results := make(chan dialResult, len(dial))
	for _, t := range dial {
		go func() {
			leg, err := a.sw.Dial(rctx, t, dopts)
			results <- dialResult{leg, err}
		}()
	}

	// Wait for all legs, so that a leg that answers late is hung up.
	var (
		won   peer
		cause int
		busy  = len(targets) - len(dial)
	)
	for pending := len(dial); pending > 0; {
		select {
		case r := <-results:
			pending--
			switch {
			case r.err == nil && won == nil:
				won = legPeer{r.leg}
				cancel()
			case r.err == nil:
				r.leg.Hangup(context.WithoutCancel(ctx), 16) // another target was first
			default:
				c := causeOf(rctx, r.err)
				if c == causeBusy {
					busy++
				} else if cause == 0 {
					cause = c
				}
			}
		case h := <-picks:
			if won != nil {
				h.Release(module.ErrNotPicked)
				continue
			}
			p, err := take(ctx, call, h, opts.mode)
			if err != nil {
				h.Release(err)
				continue
			}
			won = p
			cancel()
		}
	}
	switch {
	case won != nil:
		return won, 0
	case busy == len(targets):
		return nil, causeBusy
	case cause == 0:
		return nil, causeNoAnswer
	}
	return nil, cause
}

// causeOf returns the Q.850 cause of a failed Dial.
//
//   - rctx: the context of the ring step. When its ring time is over,
//     the cause is "no answer".
func causeOf(rctx context.Context, err error) int {
	if errors.Is(rctx.Err(), context.DeadlineExceeded) {
		return causeNoAnswer
	}
	if de, ok := errors.AsType[*module.DialError](err); ok {
		return de.Cause
	}
	return causeNoAnswer
}

// take answers a call that picks up, with a codec that the caller also
// offered.
//
//   - call: the ringing call.
//   - h: the call that picks up.
func take(ctx context.Context, call module.Call, h module.Handoff, mode media.Mode) (peer, error) {
	f, ok := commonFormat(call.Offered(), h.Call.Offered())
	if !ok {
		return nil, module.ErrNotPicked
	}
	if mode == media.ModeData {
		if err := h.Call.SetMode(mode); err != nil {
			return nil, err
		}
	}
	if err := h.Call.SetFormat(f); err != nil {
		return nil, err
	}
	if err := h.Call.Answer(ctx); err != nil {
		return nil, err
	}
	return handoffPeer{h}, nil
}

// commonFormat returns the first format of a that has a codec of b.
func commonFormat(a, b []media.Format) (media.Format, bool) {
	for _, f := range a {
		for _, g := range b {
			if f.Codec == g.Codec {
				return f, true
			}
		}
	}
	return media.Format{}, false
}

// releaseAll releases the handoffs that are still on picks.
func releaseAll(picks <-chan module.Handoff) {
	for {
		select {
		case h := <-picks:
			h.Release(module.ErrNotPicked)
		default:
			return
		}
	}
}

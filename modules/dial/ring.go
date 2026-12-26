package dial

import (
	"cmp"
	"context"
	"errors"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// peer is what answered a ring step: a leg, or a call that picked up.
type peer interface {
	// side returns the peer as a side of a bridge.
	side() *side
}

// legPeer is an outgoing leg that answered. The bridge hangs it up.
type legPeer struct {
	module.Leg
	target string // the target that answered, for example "sip:201"
}

func (p legPeer) side() *side { return newSide(p.Leg, nil) }

// handoffPeer is a call that picked up the ringing call. The bridge
// gives it back to its own app, which hangs it up.
type handoffPeer struct{ h module.Handoff }

func (p handoffPeer) side() *side { return newSide(p.h.Call, func() { p.h.Release(nil) }) }

// dialResult is the end of one Dial of a ring step.
type dialResult struct {
	leg    module.Leg
	err    error
	target string // the target of the Dial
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
	refused := false
	caller := call.Caller()
	for _, t := range targets {
		u := a.localUser(t)
		if u != "" {
			f := a.userFeatures(ctx, u)
			if nt := a.filtered(t, u, f, caller, opts); nt != t {
				t, u = nt, a.localUser(nt)
				if u != "" {
					f = a.userFeatures(ctx, u)
				}
			}
			if refuses(f, caller) {
				a.log.Info(a.info.ID+": the user refuses the caller", "user", u, "caller", caller.User)
				refused = true
				continue
			}
			if f.DND || a.waitingOff(u, f) {
				continue // busy
			}
		}
		if ok, err := a.limits.allow(opts.limit, t); !ok {
			a.log.Warn(a.info.ID+": call limit", "target", t, "limit", opts.limit, "err", err)
			refused = true
			continue
		}
		dial = append(dial, t)
		if u != "" {
			users = append(users, u)
		}
	}
	if len(dial) == 0 && refused {
		return nil, causeRejected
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

	module.NotesFrom(ctx).AddRang(users...)
	rctx, cancel := context.WithTimeout(ctx, opts.ring)
	defer cancel()
	from, err := a.callerID(caller, opts.cid)
	if err != nil {
		a.log.Warn(a.info.ID+": caller ID refused", "user", caller.User, "cid", opts.cid, "err", err)
		return nil, causeRejected
	}
	dopts := module.DialOptions{Caller: caller, From: cmp.Or(from, caller.User), KeepFrom: from != "", Formats: call.Offered(), Mode: opts.mode, AutoAnswer: opts.intercom, Tariff: opts.tariff, Hide: a.hides(ctx, caller, opts), Parent: call.ID(),
		Alert: a.rings.alertInfo(opts.alert, caller.User)}
	if v, ok := module.As[module.VideoCall](call); ok && opts.mode == media.ModeVoice {
		dopts.Video = v.VideoCodecs() // the legs offer the video of the caller
	}
	dopts.RTT = offersRTT(call, opts)
	// A leg that accepts with a key can take longer than the ring
	// time: its check ends only when another leg wins or the caller
	// hangs up.
	cctx, stopConfirm := context.WithCancel(ctx)
	defer stopConfirm()
	results := make(chan dialResult, len(dial))
	for _, t := range dial {
		go func() {
			leg, err := a.sw.Dial(rctx, t, dopts)
			if err == nil && a.needsConfirm(t, opts) && !a.confirm(cctx, leg, opts) {
				leg.Hangup(context.WithoutCancel(ctx), 16)
				leg, err = nil, &module.DialError{Cause: causeNoAnswer, Text: "not accepted"}
			}
			results <- dialResult{leg, err, t}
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
				won = legPeer{r.leg, r.target}
				module.NotesFrom(ctx).SetPeer(r.target)
				module.NotesFrom(ctx).SetPeerLeg(r.leg)
				cancel()
				stopConfirm()
			case r.err == nil:
				r.leg.Hangup(context.WithoutCancel(ctx), 16) // another target was first
			default:
				if de, ok := errors.AsType[*module.DialError](r.err); ok && de.Completion != nil && opts.cc != nil {
					*opts.cc = de.Completion
				}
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
			stopConfirm()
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
		if de.Declined {
			return causeBusy // the person sends the call on, as for busy
		}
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

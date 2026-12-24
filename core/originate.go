package core

import (
	"context"
	"errors"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// Originate dials a target, and when it answers, routes the leg to a
// number of the dialplan, as if the leg called that number. The
// control API uses it, for example to ring a phone and then connect it
// to an outgoing number (click to call).
//
//   - target: what to dial, for example "sip:201".
//   - dest: the number to route the answered leg to.
//   - caller: the caller of the route; its Context selects the
//     context. The policy of the dial checks it.
//   - ring: how long the target rings.
//
// It returns when the target answers, with the call ID of the leg and
// a channel that gets the result of the route. The route runs until
// the leg hangs up or EndCall ends it.
func (s *Switch) Originate(d *Dialplan, target, dest string, caller guard.Caller, ring time.Duration) (string, <-chan error, error) {
	if dest == "" {
		return "", nil, errors.New("core: originate: no number to route to")
	}
	rctx, cancel := context.WithTimeout(context.Background(), ring)
	defer cancel()
	leg, err := s.Dial(rctx, target, module.DialOptions{Caller: caller, From: caller.User, Mode: media.ModeVoice})
	if err != nil {
		return "", nil, err
	}
	call := &legCall{Leg: leg, caller: caller}
	done := make(chan error, 1)
	go func() {
		err := d.Route(context.Background(), call, dest)
		leg.Hangup(context.Background(), CauseNormal)
		done <- err
	}()
	return leg.ID(), done, nil
}

// AnsweredCall returns a call for an outgoing leg that answered, so
// that the dialplan can route it as if the leg called a number. For
// example, a reminder call sends the person to a desk.
//
//   - leg: the answered leg.
//   - caller: the caller of the route; its Context selects the
//     context.
func AnsweredCall(leg module.Leg, caller guard.Caller) module.Call {
	return &legCall{Leg: leg, caller: caller}
}

// legCall is an outgoing leg that the dialplan routes as a call. It is
// answered already.
type legCall struct {
	module.Leg
	caller guard.Caller
}

// UnwrapLeg returns the leg, so that module.As finds its capabilities.
func (c *legCall) UnwrapLeg() module.Leg { return c.Leg }

// Caller returns the caller that Originate got.
func (c *legCall) Caller() guard.Caller { return c.caller }

// Offered returns the format of the leg: the only one it has.
func (c *legCall) Offered() []media.Format { return []media.Format{c.Leg.Media().Format()} }

// Ring does nothing: the leg is answered.
func (c *legCall) Ring(context.Context) error { return nil }

// Answer does nothing: the leg is answered.
func (c *legCall) Answer(context.Context) error { return nil }

// SetMode accepts voice mode only: the leg is answered as a voice leg.
func (c *legCall) SetMode(m media.Mode) error {
	if m != media.ModeVoice {
		return errors.New("core: an originated leg is a voice leg")
	}
	return nil
}

// SetFormat accepts the format of the leg only.
func (c *legCall) SetFormat(f media.Format) error {
	if f.Codec != c.Leg.Media().Format().Codec {
		return errors.New("core: an originated leg has one format")
	}
	return nil
}

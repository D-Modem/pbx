package isup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/ss7/isup"
	"github.com/D-Modem/pbx/service/guard"
)

// leg is a call on a circuit, incoming or outgoing.
type leg struct {
	g    *group
	call *isup.Call
	sess *rtp.Session
	once sync.Once
}

// ID returns the group and the CIC.
func (l *leg) ID() string { return fmt.Sprintf("isup-%s-%d", l.g.cfg.Name, l.call.CIC) }

// Media returns the RTP of the circuit.
func (l *leg) Media() media.Endpoint { return l.sess }

// Ended is closed when the call ends.
func (l *leg) Ended() <-chan struct{} { return l.call.Done() }

// Hangup sends REL and closes the RTP.
func (l *leg) Hangup(_ context.Context, cause int) error {
	l.call.Release(uint8(cause))
	l.close()
	return nil
}

// close closes the RTP once.
func (l *leg) close() { l.once.Do(func() { l.sess.Close() }) }

// watch closes the RTP when the far end ends the call, so that a bridge
// sees the end.
func (l *leg) watch() {
	<-l.call.Done()
	l.close()
}

// inCall is an incoming call (module.Call).
type inCall struct {
	leg
	caller guard.Caller
}

// Caller returns the calling number, the group and its context.
func (c *inCall) Caller() guard.Caller { return c.caller }

// Offered returns the codec of the group.
func (c *inCall) Offered() []media.Format { return []media.Format{c.g.format} }

// Ring sends ACM.
func (c *inCall) Ring(context.Context) error { return c.call.Alert() }

// Answer sends ANM or CON.
func (c *inCall) Answer(context.Context) error { return c.call.Answer() }

// SetMode accepts all modes: the circuit is 64 kbit/s G.711.
func (c *inCall) SetMode(media.Mode) error { return nil }

// SetFormat accepts only the codec of the group.
func (c *inCall) SetFormat(f media.Format) error {
	if f.Codec != c.g.format.Codec {
		return fmt.Errorf("isup: the circuits use %v", c.g.format.Codec)
	}
	return nil
}

// incoming routes an incoming call.
func (c *Channel) incoming(g *group, call *isup.Call) {
	c.mu.Lock()
	ctx, r := c.ctx, c.router
	c.mu.Unlock()
	if r == nil {
		call.Release(41)
		return
	}
	sess, err := g.openMedia(call.CIC)
	if err != nil {
		c.log.Warn("isup: rtp", "group", g.cfg.Name, "cic", call.CIC, "err", err)
		call.Release(41)
		return
	}
	in := &inCall{leg: leg{g: g, call: call, sess: sess}}
	in.caller = guard.Caller{Trunk: g.cfg.Name, Context: g.context}
	if n := call.Setup.Calling; n != nil {
		in.caller.User = text(*n)
	}
	go in.watch()
	dest := text(call.Setup.Called)
	if dest == "" {
		dest = "s"
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-call.Done():
			cancel()
		case <-cctx.Done():
		}
	}()
	err = r.Route(cctx, in, dest)
	cause := 16
	if err != nil && !errors.Is(err, context.Canceled) {
		c.log.Info("isup: call ended", "id", in.ID(), "dest", dest, "err", err)
		var de *module.DialError
		switch {
		case errors.As(err, &de):
			cause = de.Cause
		default:
			cause = 41
		}
	}
	in.Hangup(context.Background(), cause)
}

// Dial makes an outgoing call: "isup:number@group", or "isup:number"
// with the first group.
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	dest, ok := strings.CutPrefix(target, "isup:")
	number, name, viaGroup := strings.Cut(dest, "@")
	if !ok || number == "" || len(c.groups) == 0 {
		return nil, &module.DialError{Cause: 28, Text: "invalid target " + target}
	}
	g := c.groups[0]
	if viaGroup {
		g = nil
		for _, x := range c.groups {
			if x.cfg.Name == name {
				g = x
			}
		}
		if g == nil {
			return nil, &module.DialError{Cause: 3, Text: "no circuit group " + name}
		}
	}
	setup := isup.Setup{Called: g.number(number), TMR: isup.TMRSpeech}
	setup.Called.Complete = true
	if opts.Mode == media.ModeData {
		setup.TMR = isup.TMR64k
	}
	from := opts.From
	if from == "" {
		from = opts.Caller.User
	}
	if from != "" && strings.Trim(from, "+0123456789") == "" {
		n := g.number(from)
		setup.Calling = &n
	}
	// At dual seizure, the far end keeps the circuit: try another one.
	for range 3 {
		l, err := c.dial(ctx, g, setup)
		if !errors.Is(err, isup.ErrDualSeizure) {
			return l, err
		}
	}
	return nil, &module.DialError{Cause: 34, Text: isup.ErrDualSeizure.Error()}
}

// dial makes one attempt of an outgoing call on a group.
func (c *Channel) dial(ctx context.Context, g *group, setup isup.Setup) (module.Leg, error) {
	call, err := g.isup.Originate(setup)
	switch {
	case errors.Is(err, isup.ErrNoCircuit):
		return nil, &module.DialError{Cause: 34, Text: err.Error()}
	case errors.Is(err, isup.ErrFormat):
		return nil, &module.DialError{Cause: 28, Text: err.Error()} // invalid number format
	case err != nil:
		return nil, &module.DialError{Cause: 38, Text: err.Error()} // network out of order
	}
	sess, err := g.openMedia(call.CIC)
	if err != nil {
		call.Release(41)
		return nil, &module.DialError{Cause: 47, Text: err.Error()}
	}
	l := &leg{g: g, call: call, sess: sess}
	for {
		select {
		case ev := <-call.Events():
			switch ev.Kind {
			case isup.Answered:
				go l.watch()
				return l, nil
			case isup.Released:
				l.close()
				return nil, &module.DialError{Cause: int(ev.Cause), Text: fmt.Sprintf("released, cause %d", ev.Cause)}
			case isup.DualSeizure:
				l.close()
				return nil, isup.ErrDualSeizure
			}
		case <-ctx.Done():
			l.Hangup(context.Background(), 16)
			return nil, &module.DialError{Cause: 16, Text: ctx.Err().Error()}
		}
	}
}

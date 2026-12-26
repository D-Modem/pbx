package r2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/mfr2"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/r2"
	"github.com/D-Modem/pbx/service/guard"
)

// The times of the line signals.
const (
	seizeLimit = 2 * time.Second  // the time for the seize acknowledgement
	clearLimit = 30 * time.Second // the time for the far end to clear
)

// leg is a call on a timeslot, incoming or outgoing.
type leg struct {
	t     *timeslot
	ended chan struct{} // closed when the far end clears
	once  sync.Once     // closes ended
	hang  sync.Once     // the release of the timeslot
}

// ID returns the span and the timeslot.
func (l *leg) ID() string { return fmt.Sprintf("r2-%s-%d", l.t.s.cfg.Name, l.t.n) }

// Media returns the audio of the timeslot.
func (l *leg) Media() media.Endpoint { return audio{t: l.t, ended: l.ended} }

// Ended is closed when the call ends.
func (l *leg) Ended() <-chan struct{} { return l.ended }

// end closes ended once.
func (l *leg) end() { l.once.Do(func() { close(l.ended) }) }

// watch closes ended when the far end sends its clear signal. It stops
// when ended closes for another reason.
//
//   - clear: the A and B bits of the clear signal of the far end.
func (l *leg) watch(clear byte) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-l.ended:
			cancel()
		case <-ctx.Done():
		}
	}()
	if l.t.wait(ctx, func(ab byte) bool { return ab == clear }, 0) == nil {
		l.end()
	}
}

// inCall is an incoming call (module.Call).
type inCall struct {
	leg
	caller   guard.Caller
	offer    *r2.Offer
	mf       *mfPath
	finished bool // the group B signal is sent
	mu       sync.Mutex
}

// Caller returns the calling number, the span and its context.
func (c *inCall) Caller() guard.Caller { return c.caller }

// Offered returns the G.711 law of the span.
func (c *inCall) Offered() []media.Format { return []media.Format{c.t.s.format()} }

// SetMode accepts all modes: the timeslot is 64 kbit/s G.711.
func (c *inCall) SetMode(media.Mode) error { return nil }

// SetFormat accepts only the law of the span.
//
//   - f: the format.
func (c *inCall) SetFormat(f media.Format) error {
	if f.Codec != c.t.s.format().Codec {
		return fmt.Errorf("r2: the span uses %v", c.t.s.format().Codec)
	}
	return nil
}

// finish sends the group B signal one time and stops the register
// path.
//
//   - ctx: ends the wait for the far end.
//   - r: the result.
func (c *inCall) finish(ctx context.Context, r r2.Result) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished {
		return nil
	}
	c.finished = true
	err := c.offer.Finish(ctx, r)
	c.mf.stop()
	return err
}

// Ring sends the group B signal "line free": the far end gives the
// ring tone.
func (c *inCall) Ring(ctx context.Context) error { return c.finish(ctx, r2.Accept) }

// Answer sends the answer signal.
func (c *inCall) Answer(ctx context.Context) error {
	if err := c.finish(ctx, r2.Accept); err != nil {
		return err
	}
	c.t.send(r2.LineAnswer)
	return nil
}

// Hangup ends the call: a group B signal before the ring, else the
// clear back signal. Then it waits for the clear forward of the far
// end, and makes the timeslot idle.
//
//   - cause: the Q.850 cause.
func (c *inCall) Hangup(_ context.Context, cause int) error {
	c.hang.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), clearLimit)
		defer cancel()
		c.finish(ctx, resultOf(cause))
		c.t.send(r2.LineClearBack)
		c.t.wait(ctx, func(ab byte) bool { return ab == r2.LineClearForward }, 0)
		c.end()
		c.t.send(r2.LineIdleBack)
		c.t.release()
	})
	return nil
}

// resultOf gives the group B signal of a Q.850 cause.
//
//   - cause: the cause.
func resultOf(cause int) r2.Result {
	switch cause {
	case 16, 19, 31:
		return r2.Accept
	case 17:
		return r2.Busy
	case 1, 3, 28:
		return r2.Unallocated
	case 22:
		return r2.NumberChanged
	case 27, 38:
		return r2.OutOfOrder
	}
	return r2.Congestion
}

// incoming runs the register phase of a seize of the far end, and
// routes the call. The timeslot is claimed; incoming makes it idle at
// the end.
//
//   - ctx: the life of the timeslot.
//   - t: the timeslot.
func (c *Channel) incoming(ctx context.Context, t *timeslot) {
	c.mu.Lock()
	r := c.router
	c.mu.Unlock()
	s := t.s
	t.send(r2.LineSeizeAck)
	in := &inCall{leg: leg{t: t, ended: make(chan struct{})}}
	in.mf = startMF(ctx, t, mfr2.Backward)
	o := r2.Options{MaxDNIS: s.cfg.MaxDNIS, MaxANI: s.maxANI}
	offer, err := r2.Receive(ctx, s.v, in.mf, o, c.timers)
	if err != nil || r == nil {
		s.log.Info("r2: incoming register", "timeslot", t.n, "err", err)
		in.mf.stop()
		in.finished = true
		in.Hangup(ctx, 41)
		return
	}
	in.offer = offer
	in.caller = guard.Caller{Trunk: s.cfg.Name, Context: s.context}
	if !offer.ANIRestricted {
		in.caller.User = offer.ANI
	}
	go in.watch(r2.LineClearForward)
	dest := offer.DNIS
	s.log.Info("r2: incoming call", "timeslot", t.n, "dnis", dest, "ani", offer.ANI, "category", offer.Category)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-in.ended:
			cancel()
		case <-cctx.Done():
		}
	}()
	cause := 16
	if err := r.Route(cctx, in, dest); err != nil && !errors.Is(err, context.Canceled) {
		s.log.Info("r2: call ended", "id", in.ID(), "dest", dest, "err", err)
		cause = 41
		var de *module.DialError
		if errors.As(err, &de) {
			cause = de.Cause
		}
	}
	in.Hangup(context.Background(), cause)
}

// outLeg is an outgoing call.
type outLeg struct{ leg }

// Hangup sends the clear forward signal, and waits until the far end
// is idle.
//
//   - cause: not used: R2 has no cause.
func (o *outLeg) Hangup(context.Context, int) error {
	o.hang.Do(func() { o.clear() })
	return nil
}

// clear sends the clear forward signal and makes the timeslot idle
// when the far end is idle.
func (o *outLeg) clear() {
	ctx, cancel := context.WithTimeout(context.Background(), clearLimit)
	defer cancel()
	o.t.send(r2.LineClearForward)
	o.t.wait(ctx, func(ab byte) bool { return ab == r2.LineIdleBack }, 0)
	o.end()
	o.t.release()
}

// Dial makes an outgoing call: "r2:number@span", or "r2:number" with
// the first span. It returns when the far end answers.
//
//   - ctx: ends the call before the answer.
//   - target: the target.
//   - opts: the caller ID and the privacy.
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	dest, ok := strings.CutPrefix(target, "r2:")
	num, name, viaSpan := strings.Cut(dest, "@")
	if !ok || num == "" || len(c.spans) == 0 || strings.Trim(num, "0123456789") != "" {
		return nil, &module.DialError{Cause: 28, Text: "invalid target " + target}
	}
	s := c.spans[0]
	if viaSpan {
		s = nil
		for _, x := range c.spans {
			if x.cfg.Name == name {
				s = x
			}
		}
		if s == nil {
			return nil, &module.DialError{Cause: 3, Text: "no span " + name}
		}
	}
	var t *timeslot
	for _, x := range s.slots {
		if x.claim(stateOut) {
			t = x
			break
		}
	}
	if t == nil {
		return nil, &module.DialError{Cause: 34, Text: "no free timeslot on span " + s.cfg.Name}
	}
	from := strings.TrimPrefix(cmpOr(opts.From, opts.Caller.User), "+")
	if strings.Trim(from, "0123456789") != "" {
		from = ""
	}
	call := r2.Call{DNIS: num, ANI: from, ANIRestricted: opts.Hide, Category: r2.CategoryNational}
	return c.dial(ctx, t, call)
}

// cmpOr returns a, or b when a is empty.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// dial seizes a claimed timeslot, runs the register phase, and waits
// for the answer.
//
//   - ctx: ends the call before the answer.
//   - t: the timeslot.
//   - call: the address and the caller.
func (c *Channel) dial(ctx context.Context, t *timeslot, call r2.Call) (module.Leg, error) {
	s := t.s
	o := &outLeg{leg: leg{t: t, ended: make(chan struct{})}}
	fail := func(cause int, text string) (module.Leg, error) {
		o.Hangup(ctx, cause)
		return nil, &module.DialError{Cause: cause, Text: text}
	}
	t.send(r2.LineSeize)
	if err := t.wait(ctx, func(ab byte) bool { return ab == r2.LineSeizeAck }, seizeLimit); err != nil {
		return fail(34, "no seize acknowledgement")
	}
	mf := startMF(ctx, t, mfr2.Forward)
	res, err := r2.Dial(ctx, s.v, mf, call, c.timers)
	mf.stop()
	if err != nil {
		s.log.Info("r2: outgoing register", "timeslot", t.n, "err", err)
		return fail(41, err.Error())
	}
	if res != r2.Accept && res != r2.AcceptNoCharge {
		return fail(res.Cause(), res.String())
	}
	// The far end rings: wait for the answer, or for its clear.
	var answered bool
	err = t.wait(ctx, func(ab byte) bool {
		answered = ab == r2.LineAnswer
		return answered || ab == r2.LineIdleBack
	}, 0)
	if err != nil {
		return fail(16, err.Error())
	}
	if !answered {
		return fail(16, "the far end cleared")
	}
	go o.watch(r2.LineClearBack)
	return o, nil
}

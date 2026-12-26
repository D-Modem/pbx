package isdn

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/service/guard"
)

// signal is the call control of one call: a Q.931 call or a DPNSS
// call.
type signal interface {
	Done() <-chan struct{}
	Alert()
	Answer()
	Release(cause uint8)
}

// leg is a call on a B channel, incoming or outgoing.
type leg struct {
	s    *span
	call signal
	ch   int // the B channel
	b    bchan
	once sync.Once
}

// ID returns the span and the B channel.
func (l *leg) ID() string { return fmt.Sprintf("isdn-%s-%d", l.s.cfg.Name, l.ch) }

// Media returns the audio of the B channel.
func (l *leg) Media() media.Endpoint { return l.b }

// Ended is closed when the call ends.
func (l *leg) Ended() <-chan struct{} { return l.call.Done() }

// Hangup sends DISCONNECT and closes the B channel.
func (l *leg) Hangup(_ context.Context, cause int) error {
	l.call.Release(uint8(cause))
	l.close()
	return nil
}

// close closes the B channel once.
func (l *leg) close() { l.once.Do(func() { l.b.Close() }) }

// watch closes the B channel when the far end ends the call, so that a
// bridge sees the end.
func (l *leg) watch() {
	<-l.call.Done()
	l.close()
}

// inCall is an incoming call (module.Call).
type inCall struct {
	leg
	caller guard.Caller
	setup  *q931.Setup // the SETUP of a Q.931 call; nil for DPNSS
}

// Caller returns the calling number, the span and its context.
func (c *inCall) Caller() guard.Caller { return c.caller }

// DataProtocol returns the protocol of a data call on the B channel,
// from the SETUP (module.DataBearer).
func (c *inCall) DataProtocol() string {
	if c.setup == nil {
		return ""
	}
	return c.setup.DataProtocol()
}

// Offered returns the G.711 law of the span.
func (c *inCall) Offered() []media.Format { return []media.Format{c.s.format()} }

// Ring sends ALERTING.
func (c *inCall) Ring(context.Context) error { c.call.Alert(); return nil }

// Answer sends CONNECT.
func (c *inCall) Answer(context.Context) error { c.call.Answer(); return nil }

// SetMode accepts all modes: the B channel opens in the mode of the
// bearer of the call.
func (c *inCall) SetMode(media.Mode) error { return nil }

// SetFormat accepts only the law of the span.
func (c *inCall) SetFormat(f media.Format) error {
	if f.Codec != c.s.format().Codec {
		return fmt.Errorf("isdn: the span uses %v", c.s.format().Codec)
	}
	return nil
}

// format returns the G.711 format of the span.
func (s *span) format() media.Format {
	if s.ulaw {
		return media.G711u20
	}
	return media.G711a20
}

// text returns a received number as a dialplan string: "+" before an
// international number.
func text(n q931.Number) string {
	if n.Type == q931.NumInternational && n.Digits != "" {
		return "+" + n.Digits
	}
	return n.Digits
}

// number makes the Q.931 number of a dialled or calling number.
func number(s string) q931.Number {
	if d, ok := strings.CutPrefix(s, "+"); ok {
		return q931.Number{Digits: d, Type: q931.NumInternational, Plan: 1}
	}
	return q931.Number{Digits: s, Plan: 1}
}

// incoming routes an incoming Q.931 call.
func (c *Channel) incoming(s *span, call *q931.Call) {
	if call.Register || call.Signal {
		call.Release(69) // requested facility not implemented
		return
	}
	data := call.Setup.Bearer.Transfer == q931.TransferDigital
	in := c.newIncoming(s, call, call.Channel, data)
	if in == nil {
		return
	}
	in.setup = &call.Setup
	if n := call.Setup.Calling; n != nil {
		in.caller.User = text(*n)
	}
	s.readSetup(&in.caller, call.Setup.Facility)
	c.route(in, text(call.Setup.Called))
}

// newIncoming opens the B channel of an incoming call. It returns nil
// after it ends the call if D-PBX cannot take it.
//
//   - ch: the B channel.
//   - data: a data call; the B channel opens with no echo canceller.
func (c *Channel) newIncoming(s *span, call signal, ch int, data bool) *inCall {
	c.mu.Lock()
	r := c.router
	c.mu.Unlock()
	if r == nil {
		call.Release(41)
		return nil
	}
	b, err := s.line.B(ch, data)
	if err != nil {
		s.log.Warn("isdn: B channel", "channel", ch, "err", err)
		call.Release(44)
		return nil
	}
	in := &inCall{leg: leg{s: s, call: call, ch: ch, b: b}}
	in.caller = guard.Caller{Trunk: s.cfg.Name, Context: s.context}
	go in.watch()
	return in
}

// route gives an incoming call to the dialplan and ends it after.
//
//   - dest: the called number; "" for none.
func (c *Channel) route(in *inCall, dest string) {
	c.mu.Lock()
	ctx, r := c.ctx, c.router
	c.mu.Unlock()
	if dest == "" {
		dest = "s"
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-in.call.Done():
			cancel()
		case <-cctx.Done():
		}
	}()
	err := r.Route(cctx, in, dest)
	cause := 16
	if err != nil && !errors.Is(err, context.Canceled) {
		in.s.log.Info("isdn: call ended", "id", in.ID(), "dest", dest, "err", err)
		var de *module.DialError
		if errors.As(err, &de) {
			cause = de.Cause
		} else {
			cause = 41
		}
	}
	in.Hangup(context.Background(), cause)
}

// Dial makes an outgoing call: "isdn:number@span", or "isdn:number"
// with the first span. A call in data mode is a 64 kbit/s
// unrestricted digital call (UDI).
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	dest, ok := strings.CutPrefix(target, "isdn:")
	num, name, viaSpan := strings.Cut(dest, "@")
	if !ok || num == "" || len(c.spans) == 0 || strings.Trim(num, "+0123456789*#") != "" {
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
	if s.dpnss != nil {
		return c.dialDPNSS(ctx, s, num, opts)
	}
	data := opts.Mode == media.ModeData
	st := q931.Setup{Called: number(num), Bearer: q931.Bearer{Transfer: q931.TransferSpeech, ULaw: s.ulaw}}
	if data {
		st.Bearer.Transfer = q931.TransferDigital
	}
	from := opts.From
	if from == "" {
		from = opts.Caller.User
	}
	if from != "" && strings.Trim(from, "+0123456789") == "" {
		n := number(from)
		st.Calling = &n
	}
	st.Facility = s.setupFacility(opts.Caller, opts.Hide)
	// At glare, the network keeps the B channel: try another one.
	for range 3 {
		l, err := c.dial(ctx, s, st, data)
		if err != errGlare {
			return l, err
		}
	}
	return nil, &module.DialError{Cause: 34, Text: q931.ErrGlare.Error()}
}

// errGlare tells dial to try again.
var errGlare = q931.ErrGlare

// dial makes one attempt of an outgoing call.
func (c *Channel) dial(ctx context.Context, s *span, st q931.Setup, data bool) (module.Leg, error) {
	call, err := s.q931.Originate(st)
	var early []byte // the call completion offer of ALERTING, for no answer
	switch {
	case errors.Is(err, q931.ErrNoChannel):
		return nil, &module.DialError{Cause: 34, Text: err.Error()}
	case err != nil:
		return nil, &module.DialError{Cause: 38, Text: err.Error()} // network out of order
	}
	for {
		select {
		case ev := <-call.Events():
			switch ev.Kind {
			case q931.Ringing:
				if offersCC(ev.Facility) {
					early = ev.Facility
				}
			case q931.Answered:
				b, err := s.line.B(call.Channel, data)
				if err != nil {
					call.Release(47)
					return nil, &module.DialError{Cause: 47, Text: err.Error()}
				}
				l := &leg{s: s, call: call, ch: call.Channel, b: b}
				go l.watch()
				return l, nil
			case q931.Released:
				return nil, &module.DialError{Cause: int(ev.Cause), Text: fmt.Sprintf("released, cause %d", ev.Cause),
					Completion: c.completion(s, st, ev.Facility, false)}
			case q931.Glare:
				return nil, errGlare
			}
		case <-ctx.Done():
			call.Release(16)
			return nil, &module.DialError{Cause: 16, Text: ctx.Err().Error(), Completion: c.completion(s, st, early, true)}
		}
	}
}

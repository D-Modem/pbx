package iax

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/codec"
	"github.com/D-Modem/pbx/protocol/iax"
	"github.com/D-Modem/pbx/service/guard"
)

// line is the part of an IAX2 call and an IAX2 leg that they share: the
// protocol call and its audio.
type line struct {
	p *pcall

	mu     sync.Mutex
	ep     *endpoint      // nil before the format is known
	narrow media.Endpoint // the G.711 view of ep
}

// ID returns "iax-<local call number>-<far address>", for the logs.
func (l *line) ID() string { return fmt.Sprintf("iax-%d-%s", l.p.local, l.p.addr) }

// setFormat makes the audio of the call in an IAX2 format.
func (l *line) setFormat(bit uint64) {
	ep := newEndpoint(l.p, bit)
	l.p.mu.Lock()
	l.p.ep = ep
	if l.p.closed {
		ep.close()
	}
	l.p.mu.Unlock()
	l.mu.Lock()
	l.ep, l.narrow = ep, codec.Narrow(ep, media.CodecPCMU)
	l.mu.Unlock()
}

// Media returns the G.711 audio of the call; nil before the format is
// known.
func (l *line) Media() media.Endpoint {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.narrow == nil {
		return nil
	}
	return l.narrow
}

// NativeMedia returns the audio in the codec of the call
// (module.NativeMedia).
func (l *line) NativeMedia() media.Endpoint {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ep == nil {
		return nil
	}
	return l.ep
}

// Ended is closed when the call ends.
func (l *line) Ended() <-chan struct{} { return l.p.done }

// hangup sends HANGUP with a Q.850 cause and waits for its ACK.
//
//   - sub: CmdHangup, or CmdReject before the call is accepted.
func (l *line) hangup(sub uint64, cause int) {
	select {
	case <-l.p.done:
		return
	default:
	}
	l.p.sendIEs(sub, iax.IEs{}.AddStr(iax.IECause, causeText(cause)).AddU8(iax.IECauseCode, uint8(cause)))
	l.p.waitAcked(2 * time.Second)
	l.p.end(nil)
}

// causeText returns a text for a Q.850 cause.
func causeText(cause int) string {
	switch cause {
	case 16:
		return "Normal Clearing"
	case 17:
		return "User Busy"
	case 21:
		return "Call Rejected"
	case 34:
		return "No Circuit Available"
	case 58:
		return "Bearer Capability Not Available"
	}
	return "Cause " + strconv.Itoa(cause)
}

// call is an incoming IAX2 call (module.Call).
type call struct {
	line
	caller guard.Caller
	want   uint64 // the format that the caller asks for
	can    uint64 // the formats of the caller
	prefer []media.Codec

	cmu      sync.Mutex
	mode     media.Mode
	format   media.Codec // set by SetFormat
	accepted bool
	answered bool
}

// Caller returns who makes the call.
func (c *call) Caller() guard.Caller { return c.caller }

// Offered returns the formats of the caller, the wanted one first.
func (c *call) Offered() []media.Format {
	var out []media.Format
	if f, ok := iax.MediaFormat(c.want); ok {
		out = append(out, f)
	}
	for _, b := range []uint64{iax.FormatULaw, iax.FormatALaw, iax.FormatG722} {
		if f, ok := iax.MediaFormat(b); ok && c.can&b != 0 && b != c.want {
			out = append(out, f)
		}
	}
	return out
}

// SetMode sets the media mode. Data mode uses G.711 only.
func (c *call) SetMode(m media.Mode) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	c.mode = m
	return nil
}

// SetFormat makes the call use the codec of f, if the caller offers it.
func (c *call) SetFormat(f media.Format) error {
	b := iax.FormatOf(f.Codec)
	if b == 0 || (c.can|c.want)&b == 0 {
		return fmt.Errorf("iax: the caller does not offer %v", f.Codec)
	}
	c.cmu.Lock()
	defer c.cmu.Unlock()
	if c.accepted {
		return nil
	}
	c.format = f.Codec
	return nil
}

// accept sends ACCEPT with the format of the call, one time. c.cmu is
// held.
func (c *call) accept() error {
	if c.accepted {
		return nil
	}
	prefer := c.prefer
	switch {
	case c.format != media.CodecUnknown:
		prefer = []media.Codec{c.format}
	case c.mode == media.ModeData:
		prefer = []media.Codec{media.CodecPCMU, media.CodecPCMA}
	}
	bit := iax.Choose(c.want, c.can, prefer)
	if bit == 0 {
		return errNoFormat
	}
	c.setFormat(bit)
	c.p.sendIEs(iax.CmdAccept, iax.IEs{}.AddFormats(iax.IEFormat, bit))
	c.accepted = true
	return nil
}

// Ring sends ACCEPT and RINGING.
func (c *call) Ring(context.Context) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	if err := c.accept(); err != nil {
		return err
	}
	c.p.send(iax.TypeControl, iax.CtlRinging, nil)
	return nil
}

// Answer sends ACCEPT, if not sent, and ANSWER.
func (c *call) Answer(context.Context) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	select {
	case <-c.p.done:
		return errEnded
	default:
	}
	if c.answered {
		return nil
	}
	if err := c.accept(); err != nil {
		return err
	}
	c.p.send(iax.TypeControl, iax.CtlAnswer, nil)
	c.answered = true
	return nil
}

// Hangup ends the call: REJECT before ACCEPT, else HANGUP.
//
//   - cause: the Q.850 cause.
func (c *call) Hangup(_ context.Context, cause int) error {
	c.cmu.Lock()
	sub := uint64(iax.CmdHangup)
	if !c.accepted {
		sub = iax.CmdReject
	}
	c.cmu.Unlock()
	c.hangup(sub, cause)
	return nil
}

// incoming runs a new call from a far end: it checks the caller, and
// gives the call to the router.
//
//   - p: the call; its NEW is in p.in.
func (c *Channel) incoming(p *pcall) {
	defer p.end(nil)
	f, err := p.next(time.Second)
	if err != nil {
		return
	}
	ies, _ := iax.ParseIEs(f.Data)
	call := &call{line: line{p: p}, prefer: c.prefer, want: ies.Formats(iax.IEFormat), can: ies.Formats(iax.IECapability)}
	caller, ok := c.identify(p, ies)
	if !ok {
		call.hangup(iax.CmdReject, 21)
		return
	}
	call.caller = caller
	if iax.Choose(call.want, call.can, c.prefer) == 0 {
		c.log.Info("iax: no common codec", "from", p.addr, "format", call.want, "capability", call.can)
		call.hangup(iax.CmdReject, 58)
		return
	}
	dest := ies.Str(iax.IECalledNumber)
	if dest == "" {
		dest = "s"
	}

	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	go c.watch(ctx, p, cancel)
	err = c.router.Route(ctx, call, dest)
	if err != nil && !errors.Is(err, context.Canceled) {
		c.log.Info("iax: call ended", "id", call.ID(), "dest", dest, "err", err)
	}
	cause := 16 // normal clearing
	call.cmu.Lock()
	if err != nil && !call.answered && !errors.Is(err, context.Canceled) {
		cause = 41 // temporary failure
	}
	call.cmu.Unlock()
	call.Hangup(context.Background(), cause)
}

// watch reads the frames of a call until it ends, and cancels the call
// when the far end hangs up.
func (c *Channel) watch(ctx context.Context, p *pcall, cancel context.CancelFunc) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.done:
			cancel()
			return
		case f := <-p.in:
			if isHangup(f) {
				p.end(nil)
				cancel()
				return
			}
		}
	}
}

// isHangup tells if a frame ends the call.
func isHangup(f iax.Full) bool {
	switch f.Type {
	case iax.TypeIAX:
		return f.Sub == iax.CmdHangup || f.Sub == iax.CmdReject
	case iax.TypeControl:
		return f.Sub == iax.CtlHangup
	}
	return false
}

// identify finds who makes a call: a trunk by its address, a user that
// passes the MD5 challenge, or an anonymous caller.
//
//   - ies: the elements of the NEW.
func (c *Channel) identify(p *pcall, ies iax.IEs) (guard.Caller, bool) {
	name := ies.Str(iax.IECallingName)
	number := ies.Str(iax.IECallingNumber)
	for _, t := range c.trunks {
		if t.addr.IsValid() && t.addr.Addr() == p.addr.Addr() {
			return guard.Caller{User: number, Name: name, Trunk: t.name, Context: t.cfg.Context}, true
		}
	}
	user := ies.Str(iax.IEUsername)
	secret, known := c.cfg.Users[user]
	if !known && c.cfg.Anonymous != "" {
		return guard.Caller{User: number, Name: name, Context: c.cfg.Anonymous}, true
	}
	// An unknown user gets a challenge too, so that the answer does not
	// tell which users exist.
	challenge := iax.NewChallenge()
	p.sendIEs(iax.CmdAuthReq, iax.IEs{}.AddU16(iax.IEAuthMethods, iax.AuthMD5).AddStr(iax.IEChallenge, challenge).AddStr(iax.IEUsername, user))
	f, err := p.next(10 * time.Second)
	if err != nil {
		return guard.Caller{}, false
	}
	rep, _ := iax.ParseIEs(f.Data)
	if !known || f.Type != iax.TypeIAX || f.Sub != iax.CmdAuthRep || !iax.CheckMD5(challenge, secret, rep.Str(iax.IEMD5Result)) {
		c.log.Info("iax: call authentication failed", "user", user, "from", p.addr)
		c.ban.Fail(p.addr.Addr().String())
		return guard.Caller{}, false
	}
	c.ban.Success(p.addr.Addr().String())
	return guard.Caller{Authenticated: true, User: user, Name: name}, true
}

package sccp

import (
	"context"
	"fmt"
	"net/netip"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sccp"
	"github.com/D-Modem/pbx/service/guard"
)

// pcall is one call of a phone and its RTP session. The audio flows
// after the phone answers OpenReceiveChannel with the address of its
// RTP port.
type pcall struct {
	p     *phone
	ref   uint32 // the call reference
	line  uint32 // the line instance
	codec codec
	sess  *rtp.Session
	done  chan struct{} // closed when the call ends
	once  sync.Once

	mu      sync.Mutex
	opening bool // OpenReceiveChannel was sent
	open    bool // the phone sends and receives RTP
}

// newCall makes a call with an RTP session on the local address of the
// TCP session of the phone.
//
//   - line: the line instance.
//   - ref: the call reference.
//   - dir: sccp.Inbound or sccp.Outbound, for the log.
func (p *phone) newCall(line, ref, dir uint32) (*pcall, error) {
	cd := p.codec
	s, err := rtp.Listen(netip.AddrPortFrom(p.local, 0), rtp.SessionConfig{Format: cd.format, PT: cd.pt,
		Latch: true, DSCP: p.c.cfg.DSCP})
	if err != nil {
		return nil, err
	}
	return &pcall{p: p, ref: ref, line: line, codec: cd, sess: s, done: make(chan struct{})}, nil
}

// ln returns the line and the reference of the call, for the messages.
func (c *pcall) ln() sccp.Line { return sccp.Line{Instance: c.line, Ref: c.ref} }

// ID returns "sccp-<device>-<reference>", for the logs.
func (c *pcall) ID() string { return fmt.Sprintf("sccp-%s-%d", c.p.dev.Name, c.ref) }

// Media returns the RTP audio of the call.
func (c *pcall) Media() media.Endpoint { return c.sess }

// Ended is closed when the call ends.
func (c *pcall) Ended() <-chan struct{} { return c.done }

// openMedia asks the phone to open its RTP port, once.
func (c *pcall) openMedia() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.opening {
		return
	}
	c.opening = true
	c.p.send(sccp.NewOpenReceiveChannel(sccp.Stream{Ref: c.ref, Codec: c.codec.id, Ptime: ptime(c.codec)}))
}

// opened takes the RTP address of the phone, and tells the phone where
// to send its RTP.
func (c *pcall) opened(a sccp.OpenAck) {
	if a.Status != 0 || !a.Addr.IsValid() {
		c.p.log.Warn("sccp: the phone did not open its RTP port", "id", c.ID(), "status", a.Status)
		return
	}
	c.mu.Lock()
	c.open = true
	c.mu.Unlock()
	c.sess.SetRemote(a.Addr)
	local := netip.AddrPortFrom(c.p.local, c.sess.LocalAddr().Port())
	c.p.send(sccp.NewStartMedia(sccp.Stream{Ref: c.ref, Codec: c.codec.id, Ptime: ptime(c.codec), Remote: local}, c.p.version))
}

// ptime returns the packet time of a codec in ms.
func ptime(cd codec) uint32 { return uint32(cd.format.Ptime.Milliseconds()) }

// key gives a key of the phone in a call to the reader of the audio,
// as a DTMF event.
func (c *pcall) key(d byte) { c.sess.InjectEvent(d) }

// close ends the call once: it stops the RTP of the phone and closes
// the session. It tells if this call ended it.
//
//   - cause: the Q.850 cause, for the log.
func (c *pcall) close(cause int) bool {
	ended := false
	c.once.Do(func() {
		ended = true
		c.mu.Lock()
		opening := c.opening
		c.mu.Unlock()
		if opening {
			c.p.send(sccp.NewCloseReceiveChannel(c.ref), sccp.NewStopMedia(c.ref))
		}
		c.sess.Close()
		close(c.done)
		c.p.log.Debug("sccp: call ended", "id", c.ID(), "cause", cause)
	})
	return ended
}

// Hangup ends the call from the far side. The phone shows the end, and
// a busy or reorder tone for a failed call.
//
//   - cause: the Q.850 cause.
func (c *pcall) Hangup(_ context.Context, cause int) error {
	if c.close(cause) {
		c.p.post(endMsg{c: c, cause: cause})
	}
	return nil
}

// leg is a call to the phone that the phone answered (module.Leg).
type leg struct{ *pcall }

// inCall is a call that the phone makes (module.Call).
type inCall struct {
	*pcall
	caller guard.Caller
}

// caller returns the caller of the calls of a line.
func (p *phone) caller(l LineConfig) guard.Caller {
	ra, _ := netip.ParseAddrPort(p.conn.RemoteAddr().String())
	return guard.Caller{Authenticated: true, User: l.User, Name: labelOf(l), Context: p.dev.Context,
		Origin: guard.OriginPremises, Addr: ra.Addr().Unmap()}
}

// Caller returns the user of the line.
func (c *inCall) Caller() guard.Caller { return c.caller }

// Offered returns the codec of the phone.
func (c *inCall) Offered() []media.Format { return []media.Format{c.codec.format} }

// Ring shows the ring on the phone, with its own ringback tone.
func (c *inCall) Ring(context.Context) error {
	l := c.ln()
	c.p.send(sccp.NewCallState(sccp.StateRingOut, l), sccp.NewStartTone(sccp.ToneAlert, l))
	return nil
}

// Answer shows the call as connected and starts the audio.
func (c *inCall) Answer(context.Context) error {
	select {
	case <-c.done:
		return media.ErrClosed
	default:
	}
	c.p.connect(c.pcall)
	return nil
}

// SetMode sets the mode of the call: a data call has no comfort noise.
func (c *inCall) SetMode(m media.Mode) error {
	c.sess.SetComfortNoise(m != media.ModeData)
	return nil
}

// SetFormat accepts only the codec of the phone.
func (c *inCall) SetFormat(f media.Format) error {
	if f.Codec != c.codec.format.Codec {
		return fmt.Errorf("sccp: the phone uses %v", c.codec.format.Codec)
	}
	return nil
}

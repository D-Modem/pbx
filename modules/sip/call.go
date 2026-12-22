package sip

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/netip"
	"sync"
	"time"

	"github.com/emiago/sipgo"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/rtp"
	"github.com/D-Modem/pbx/sdp"
)

// call is an incoming SIP call. It implements module.Call.
type call struct {
	ch      *Channel
	dlg     *sipgo.DialogServerSession
	offer   *sdp.Session
	trusted bool       // from a trusted address: no RTP latching
	local   netip.Addr // the local IP address for the SDP

	mu       sync.Mutex
	mode     media.Mode
	answered bool
	ended    bool
	rtp      *rtp.Session
}

// ID returns the SIP Call-ID.
func (c *call) ID() string { return c.dlg.InviteRequest.CallID().Value() }

// SetMode sets the media mode. Call it before Answer: in data mode the
// answer prefers CLEARMODE when the caller offers it.
func (c *call) SetMode(m media.Mode) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answered && m != c.mode {
		return errors.New("sip: the mode cannot change after the answer")
	}
	c.mode = m
	return nil
}

// Media returns the RTP session of the call. It is nil before Answer.
func (c *call) Media() media.Endpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rtp == nil {
		return nil
	}
	return c.rtp
}

// Answer selects a codec, opens the RTP socket and sends 200 OK with
// the SDP answer. A second call does nothing.
func (c *call) Answer(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answered {
		return nil
	}
	if c.ended {
		return errors.New("sip: the call ended")
	}

	prefer := c.ch.prefer
	if c.mode == media.ModeData {
		prefer = append([]sdp.Codec{sdp.Clearmode}, prefer...)
	}
	codecs, err := sdp.Answer(c.offer, prefer)
	if err != nil {
		c.reject(488, "Not Acceptable Here")
		return err
	}
	ptime := c.offer.Ptime
	if ptime == 0 {
		ptime = 20 * time.Millisecond
	}
	format := media.Format{Codec: codecs[0].MediaCodec(), Rate: codecs[0].Rate, Ptime: ptime}

	sess, err := c.openRTP(format, codecs[0].PT)
	if err != nil {
		c.reject(500, "Server Internal Error")
		return err
	}
	answer := &sdp.Session{
		Origin: "dpbx", ID: uint64(time.Now().Unix()),
		Addr:   netip.AddrPortFrom(c.local, sess.LocalAddr().Port()),
		Codecs: codecs, Ptime: c.offer.Ptime, SendRecv: "sendrecv",
	}
	if err := c.dlg.RespondSDP(answer.Marshal()); err != nil {
		sess.Close()
		return err
	}
	c.rtp, c.answered = sess, true
	return nil
}

// openRTP opens an RTP session on a random even port in the configured
// range. It tries some ports, because other calls use some of them.
func (c *call) openRTP(format media.Format, pt uint8) (*rtp.Session, error) {
	cfg := rtp.SessionConfig{Format: format, PT: pt, Remote: c.offer.Addr, Latch: !c.trusted}
	lo, hi := c.ch.cfg.RTPMin/2, c.ch.cfg.RTPMax/2
	var err error
	for range 32 {
		port := uint16(2 * (lo + rand.IntN(hi-lo+1)))
		var s *rtp.Session
		if s, err = rtp.Listen(netip.AddrPortFrom(c.listenIP(), port), cfg); err == nil {
			return s, nil
		}
	}
	return nil, err
}

// listenIP returns the IP address to bind RTP sockets to: the address
// of the SIP socket.
func (c *call) listenIP() netip.Addr {
	return c.ch.LocalAddr().Addr()
}

// Hangup ends the call: BYE after the answer, or an error response
// before it.
//
//   - cause: the Q.850 cause code.
func (c *call) Hangup(ctx context.Context, cause int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hangup(ctx, cause)
}

// hangup is Hangup with c.mu held.
func (c *call) hangup(ctx context.Context, cause int) error {
	if c.ended {
		return nil
	}
	c.ended = true
	if !c.answered {
		code, reason := sipStatus(cause)
		return c.dlg.Respond(code, reason, nil)
	}
	if c.dlg.Context().Err() != nil {
		return nil // the other side sent BYE
	}
	return c.dlg.Bye(ctx)
}

// reject sends an error response before the answer. c.mu is held.
func (c *call) reject(code int, reason string) {
	c.ended = true
	c.dlg.Respond(code, reason, nil)
}

// finish ends the call after the router returns and closes the RTP
// socket.
//
//   - err: the error from the router, for the hangup cause.
func (c *call) finish(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cause := 16 // normal clearing
	if err != nil && !c.answered && !errors.Is(err, context.Canceled) {
		cause = 41 // temporary failure
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.hangup(ctx, cause); err != nil {
		c.ch.log.Debug("sip: hangup", "id", c.ID(), "err", err)
	}
	if c.rtp != nil {
		c.ch.log.Info("sip: rtp", "id", c.ID(), "stats", c.rtp.Report())
		c.rtp.Close()
	}
}

// sipStatus maps a Q.850 cause code to a SIP response (RFC 3398
// section 8.2.6.1).
func sipStatus(cause int) (int, string) {
	switch cause {
	case 1, 2, 3:
		return 404, "Not Found"
	case 17:
		return 486, "Busy Here"
	case 18, 19:
		return 480, "Temporarily Unavailable"
	case 21:
		return 403, "Forbidden"
	case 34, 38, 41, 42, 47:
		return 503, "Service Unavailable"
	case 16:
		return 487, "Request Terminated"
	default:
		return 500, "Server Internal Error"
	}
}

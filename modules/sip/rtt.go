package sip

import (
	"errors"
	"net/netip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/datachannel"
	"github.com/D-Modem/pbx/protocol/dtlssrtp"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/protocol/t140"
)

// Real-time text (RTT): a call or leg with an m=text stream (RFC 4103)
// has a socket of its own for the T.140 packets, as plain RTP video
// has. A browser sends the text on a WebRTC data channel (RFC 8865), in
// the DTLS connection of its audio. The bridge relays the text of two
// legs, and app.tty gives it to text messages.

// errNoText tells that AcceptRTT found no usable text stream in the
// offer.
var errNoText = errors.New("sip: the offer has no usable text stream")

// rttEnabled tells if the channel relays real-time text (the "rtt"
// setting; default true).
func (c *Channel) rttEnabled() bool { return c.cfg.RTT == nil || *c.cfg.RTT }

// dataUsable tells if a channel can carry the text of a browser: the
// offer has a data channel stream on the DTLS transport of its audio.
//
//   - s: the SDP of the far end.
//   - mode: the SRTP setting of the call.
func (c *Channel) dataUsable(s *sdp.Session, mode string) bool {
	return s.Data != nil && c.rttEnabled() && mode != srtpOff && s.DTLS() && s.ICEUfrag != "" &&
		s.Bundle && s.MID != "" && s.Data.MID != ""
}

// textUsable tells if a channel can carry the text stream of an SDP:
// it has T.140, and the call can carry plain RTP.
//
//   - s: the SDP of the far end.
//   - mode: the SRTP setting of the call.
func (c *Channel) textUsable(s *sdp.Session, mode string) bool {
	if s.Text == nil || !c.rttEnabled() || !plainAllowed(s, mode) {
		return false
	}
	_, _, ok := s.Text.TextPTs()
	return ok
}

// textEndpoint is the text of a call: T.140 in RTP, or a data channel.
type textEndpoint interface {
	media.TextEndpoint
	Close()
}

// rttMedia is the text stream of a call or a leg: its socket, if it
// has one, and the text endpoint. The zero value has no text. Answer
// or Dial sets it once, before the app reads it.
type rttMedia struct {
	sock *rtp.Session // nil for a data channel
	ep   textEndpoint
}

// start starts the T.140 endpoint on a socket, with the payload types
// of the far end.
//
//   - sock: the socket of the text stream.
//   - remote: the text stream of the far end.
func (r *rttMedia) start(sock *rtp.Session, remote *sdp.Video) {
	pt, red, _ := remote.TextPTs()
	r.sock, r.ep = sock, t140.NewStream(sock, t140.Config{PT: pt, RedPT: red})
}

// startData starts the text on the data channel of a browser.
//
//   - tr: the DTLS transport of the audio.
func (r *rttMedia) startData(tr *dtlssrtp.Transport) {
	r.ep = datachannel.Open(tr.AppConn())
}

// endpoint returns the text endpoint, or nil without text.
func (r *rttMedia) endpoint() media.TextEndpoint {
	if r.ep == nil {
		return nil
	}
	return r.ep
}

// close stops the text stream and closes its socket.
func (r *rttMedia) close() {
	if r.ep != nil {
		r.ep.Close()
	}
	closeRTP(r.sock)
}

// textSection returns the text section of an SDP with these codecs.
//
//   - index: the position of the m= line.
//   - local: the address of the local text socket.
func textSection(index int, local netip.AddrPort, codecs []sdp.VideoCodec) *sdp.Video {
	return &sdp.Video{Media: "text", Index: index, Addr: local, Proto: sdp.AVP, Codecs: codecs}
}

// RTTMedia returns the text of the call after Answer, or nil
// (module.RTT).
func (c *call) RTTMedia() media.TextEndpoint { return c.rtt.endpoint() }

// RTTMedia returns the text of the leg, or nil (module.RTT).
func (l *leg) RTTMedia() media.TextEndpoint { return l.rtt.endpoint() }

// RTTOffered tells if the offer of the call has a text stream that
// the channel can accept (module.RTTCall).
func (c *call) RTTOffered() bool {
	return c.ch.textUsable(c.offer, c.srtp) || c.ch.dataUsable(c.offer, c.srtp)
}

// AcceptRTT makes Answer accept the text stream of the offer
// (module.RTTCall).
func (c *call) AcceptRTT() error {
	if !c.RTTOffered() {
		return errNoText
	}
	c.mu.Lock()
	c.rttOn = true
	c.mu.Unlock()
	return nil
}

// answerText opens the text socket and adds the text stream to the
// answer, if AcceptRTT accepted it. A browser gets the data channel
// stream: startText starts its text after answerDTLS. c.mu is held.
func (c *call) answerText(answer *sdp.Session) error {
	if !c.rttOn {
		return nil
	}
	if c.ch.dataUsable(c.offer, c.srtp) {
		d := c.offer.Data
		answer.Data = &sdp.Data{Index: d.Index, MID: d.MID, SCTPPort: d.SCTPPort, MaxMessage: maxDataMessage}
		return nil
	}
	off := c.offer.Text
	sock, err := c.ch.openRTP(c.ep.bind, rtp.SessionConfig{Remote: off.Addr, Latch: !c.trusted, DSCP: c.marks.audio})
	if err != nil {
		return err
	}
	c.ch.tapRTP(sock, c.ID())
	pt, red, _ := off.TextPTs()
	answer.Text = textSection(off.Index, netip.AddrPortFrom(c.local, sock.LocalAddr().Port()), sdp.TextCodecs(pt, red))
	answer.Text.SendRecv, answer.Text.MID = answerDirection(off.SendRecv), off.MID
	c.rtt.start(sock, off)
	return nil
}

// maxDataMessage is the largest data channel message that D-PBX takes
// (a=max-message-size).
const maxDataMessage = 65536

// startText starts the text of a browser on the DTLS transport of the
// audio, if the answer has the data channel stream. c.mu is held.
//
//   - tr: the DTLS transport; nil without DTLS.
func (c *call) startText(answer *sdp.Session, tr *dtlssrtp.Transport) {
	if answer.Data == nil {
		return
	}
	if tr == nil {
		answer.Data = nil // no DTLS: the answer refuses the stream
		return
	}
	c.rtt.startData(tr)
}

// offerText opens the text socket of a leg and adds a text stream to
// its offer, if opts asks for text and the leg can carry plain RTP. It
// returns nil when the leg offers no text.
//
//   - offer: the offer, with its audio and video streams.
//   - mode: the SRTP setting of the leg.
//   - dscp: the DSCP value of the text packets: the one of the audio,
//     because text is interactive.
func (c *Channel) offerText(opts module.DialOptions, offer *sdp.Session, ep *endpoint, latch bool, mode string, dscp int) *rtp.Session {
	if !opts.RTT || !c.rttEnabled() || !plainAllowed(offer, mode) || ep.webRTC() {
		return nil
	}
	sock, err := c.openRTP(ep.bind, rtp.SessionConfig{Latch: latch, DSCP: dscp})
	if err != nil {
		c.log.Info("sip: no text socket", "err", err)
		return nil
	}
	index := offer.Index + 1
	if offer.Video != nil {
		index = offer.Video.Index + 1
	}
	offer.Text = textSection(index, netip.AddrPortFrom(offer.Addr.Addr(), sock.LocalAddr().Port()), sdp.TextCodecs(sdp.T140.PT, sdp.T140Red.PT))
	return sock
}

// answeredText starts the text of a leg from the answer. It closes the
// socket if the far end refused text.
//
//   - sock: the text socket of the offer; nil if the leg offered no
//     text.
//   - sent: the offer; its text stream goes if the far end refused it.
func (l *leg) answeredText(sock *rtp.Session, sent, answer *sdp.Session) {
	if sock == nil {
		return
	}
	if answer.Text == nil || sent.Text == nil || answer.Text.Index != sent.Text.Index || answer.Text.Addr.Port() == 0 {
		sock.Close()
		sent.Text = nil
		return
	}
	if _, _, ok := answer.Text.TextPTs(); !ok {
		sock.Close()
		sent.Text = nil
		return
	}
	sock.SetRemote(answer.Text.Addr)
	l.rtt.start(sock, answer.Text)
}

// reofferText answers the text stream of a new offer from the far end:
// it moves the text to the new address, or stops it. s.mu is held.
//
//   - next: the new answer; its Text changes.
func (s *stream) reofferText(offer *sdp.Session, next *sdp.Session) {
	if s.local.Text == nil || s.text == nil {
		return
	}
	x := *s.local.Text
	if offer.Text == nil {
		x.Addr = netip.AddrPortFrom(x.Addr.Addr(), 0) // the far end stopped the text
		next.Text = &x
		return
	}
	if a := offer.Text.Addr; a.IsValid() && !a.Addr().IsUnspecified() {
		s.text.Move(a)
	}
	x.SendRecv = answerDirection(offer.Text.SendRecv)
	next.Text = &x
}

// The calls and legs of SIP can carry real-time text.
var (
	_ module.RTTCall = (*call)(nil)
	_ module.RTT     = (*leg)(nil)
)

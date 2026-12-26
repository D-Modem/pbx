package sip

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/codec"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/dtlssrtp"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/guard"
)

// call is an incoming SIP call. It implements module.Call.
type call struct {
	ch      *Channel
	ep      *endpoint // the SIP socket of the call
	dlg     *sipgo.DialogServerSession
	offer   *sdp.Session
	srtp    string       // the SRTP setting of the call
	trusted bool         // from a trusted address: no RTP latching
	prefer  []sdp.Codec  // the codecs to answer with, in order of preference
	caller  guard.Caller // the authenticated user, or the caller ID of a trusted source
	local   netip.Addr   // the local IP address for the SDP
	marks   marks        // the DSCP values of the trunk or the line

	mu       sync.Mutex
	mode     media.Mode
	format   media.Format // from SetFormat; Codec is unknown if not set
	answered bool
	ended    bool
	rtp      *rtp.Session
	stream   *stream        // set by Answer, for a re-INVITE
	narrow   media.Endpoint // the G.711 view of rtp
	ref      *referable
	// A shared line (sca.go): the appearance of the call, and the
	// state to put back if a call that replaces a held call fails.
	sca      scaRef
	undoSCA  func()
	replaces string // the Call-ID of the Replaces header (RFC 3891); "" for none
	// The bandwidth of the call at the site of the phone (sites.go).
	grant module.Grant
	site  string
	// Video (video.go).
	videoCodecs []sdp.VideoCodec // the codecs that AcceptVideo chose, then the answered codecs
	video       *rtp.Session     // the video socket; nil without video
	bundled     *rtp.Bundle      // the video of a browser, on the socket of the audio; nil for none
	grid        grid             // the tiles and the shared screen of a browser (grid.go)
	// Real-time text (rtt.go).
	rttOn bool     // AcceptRTT accepted the text stream
	rtt   rttMedia // the text stream after Answer
}

// Replaces returns the Call-ID of the dialog that the call replaces,
// or "" (module.Replacing).
func (c *call) Replaces() string { return c.replaces }

// Transfers returns the transfer requests of the phone
// (module.Transferable).
func (c *call) Transfers() <-chan module.Transfer { return c.ref.xfers }

// Transferrer returns the caller: a transfer goes through its routes.
func (c *call) Transferrer() guard.Caller { return c.caller }

// Ended closes when the dialog ends: BYE or CANCEL.
func (c *call) Ended() <-chan struct{} { return c.dlg.Context().Done() }

// Caller returns who makes the call.
func (c *call) Caller() guard.Caller { return c.caller }

// Offered returns the formats of the offer that D-PBX knows.
func (c *call) Offered() []media.Format { return offerFormats(c.offer) }

// offerFormats returns the media formats of the known codecs of an SDP.
func offerFormats(s *sdp.Session) []media.Format {
	var out []media.Format
	for _, codec := range s.Codecs {
		if codec.MediaCodec() != media.CodecUnknown {
			out = append(out, codec.Format(s.Ptime))
		}
	}
	return out
}

// Ring sends 180 Ringing, if the call is not answered.
func (c *call) Ring(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answered || c.ended {
		return nil
	}
	return c.dlg.Respond(180, "Ringing", nil)
}

// SetFormat makes Answer use the codec of f. Call it before Answer.
func (c *call) SetFormat(f media.Format) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, o := range offerFormats(c.offer) {
		if o.Codec == f.Codec {
			c.format = f
			return nil
		}
	}
	return fmt.Errorf("sip: the caller did not offer %v", f.Codec)
}

// ID returns the SIP Call-ID.
func (c *call) ID() string { return c.dlg.InviteRequest.CallID().Value() }

// SetMode sets the media mode. Before Answer, data mode makes the
// answer prefer CLEARMODE when the caller offers it. After Answer, a
// G.711 call can change to data mode, for example a modem app after a
// voice menu: D-PBX does not change G.711 audio, so the bits stay the
// same. A CLEARMODE call cannot change to voice mode.
func (c *call) SetMode(m media.Mode) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answered && m == media.ModeVoice && c.rtp != nil && c.rtp.Format().Codec == media.CodecClearmode {
		return errors.New("sip: a CLEARMODE call cannot change to voice mode")
	}
	c.mode = m
	if c.rtp != nil {
		// A modem app after a voice menu gets no comfort noise frames.
		c.rtp.SetComfortNoise(m == media.ModeVoice)
	}
	return nil
}

// StopComfortNoise stops the comfort noise packets of the call
// (module.NoiseStopper), for a modem on a voice call.
func (c *call) StopComfortNoise() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rtp != nil {
		c.rtp.SetComfortNoise(false)
	}
}

// Media returns the audio of the call as G.711. It is nil before
// Answer.
func (c *call) Media() media.Endpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rtp == nil {
		return nil
	}
	return c.narrow
}

// NativeMedia returns the RTP session in the codec of the call
// (module.NativeMedia). It is nil before Answer.
func (c *call) NativeMedia() media.Endpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rtp == nil {
		return nil
	}
	return c.rtp
}

// dataCodecs returns the codecs of a list that can carry data: G.711
// and CLEARMODE. A modem signal does not survive a different codec.
func dataCodecs(list []sdp.Codec) []sdp.Codec {
	var out []sdp.Codec
	for _, c := range list {
		if mc := c.MediaCodec(); mc.IsG711() || mc == media.CodecClearmode {
			out = append(out, c)
		}
	}
	return out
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

	if !c.grantForMode() {
		c.reject(sipStatus(causeNoCircuit))
		return errors.New("sip: no bandwidth for a modem call at the site")
	}
	prefer := c.prefer
	switch {
	case c.grant.Format.Codec != media.CodecUnknown && c.mode != media.ModeData:
		// The site of the phone has a limit: only the admitted codec.
		prefer = []sdp.Codec{sdp.CodecOf(c.grant.Format.Codec)}
	case c.format.Codec != media.CodecUnknown:
		prefer = []sdp.Codec{sdp.CodecOf(c.format.Codec)}
	case c.mode == media.ModeData:
		prefer = append([]sdp.Codec{sdp.Clearmode}, dataCodecs(prefer)...)
	}
	if c.mode == media.ModeVoice && c.ch.comfortNoise() {
		prefer = append(slices.Clip(prefer), sdp.CN)
	}
	codecs, err := sdp.Answer(c.offer, prefer)
	if err != nil {
		c.reject(488, "Not Acceptable Here")
		return err
	}
	format := codecs[0].Format(c.offer.Ptime)
	crypto, ciph, err := answerSRTP(c.srtp, c.offer)
	if err != nil {
		c.reject(500, "Server Internal Error")
		return err
	}

	agent, iceCreds := answerICE(c.ch.iceEnabled(), c.offer)
	cfg := rtp.SessionConfig{Format: format, PT: codecs[0].PT, EventPT: ptOf(codecs, sdp.TelephoneEvent), CNPT: ptOf(codecs, sdp.CN), Remote: remoteAddr(c.offer), Latch: !c.trusted, Cipher: ciph, DSCP: c.marks.audio}
	if agent != nil {
		cfg.Checker = agent
	}
	sess, err := c.ch.openRTP(c.ep.bind, cfg)
	if err != nil {
		c.reject(500, "Server Internal Error")
		return err
	}
	c.ch.tapRTP(sess, c.ID())
	answer := &sdp.Session{
		Origin: "dpbx", ID: uint64(time.Now().Unix()),
		Addr:   netip.AddrPortFrom(c.local, sess.LocalAddr().Port()),
		Codecs: codecs, Ptime: c.offer.Ptime, SendRecv: "sendrecv",
	}
	// The answer has the m= lines of the offer, in the same order
	// (RFC 3264 section 6); the other media are refused.
	answer.MID, answer.Bundle, answer.Index, answer.Other = c.offer.MID, c.offer.Bundle, c.offer.Index, c.offer.Other
	if agent != nil {
		setICE(answer, iceCreds, c.offer)
	}
	if err := c.answerVideo(answer, sess); err != nil {
		sess.Close()
		c.reject(500, "Server Internal Error")
		return err
	}
	if err := c.answerText(answer); err != nil {
		sess.Close()
		c.closeVideo()
		c.reject(500, "Server Internal Error")
		return err
	}
	tr, err := answerDTLS(c.srtp, c.offer, answer, sess.WritePacket)
	if err != nil {
		sess.Close()
		c.closeVideo()
		c.reject(500, "Server Internal Error")
		return err
	}
	c.startText(answer, tr)
	var remoteFP string
	if tr != nil {
		sess.SetCipher(tr)
		sess.SetDTLS(tr)
		remoteFP, _ = dtlssrtp.ParseFingerprint(c.offer.Fingerprint)
	}
	var remoteKey []byte
	if crypto != nil {
		// The answer keeps the transport of the offer (RFC 3264).
		answer.Proto, answer.Crypto = c.offer.Proto, []sdp.Crypto{*crypto}
		remoteKey = usableCrypto(c.offer).Key
	}
	// Record the stream before the 200 OK: the caller can send a
	// re-INVITE as soon as it has the answer.
	req := c.dlg.InviteRequest
	st := &stream{id: c.dlg.ID, cseq: req.CSeq().SeqNo, peer: sourceAddr(req.Source()), rtp: sess, codec: codecs[0], local: answer, ref: c.ref, ep: c.ep, remoteKey: remoteKey, ice: agent, remoteFP: remoteFP, video: c.video, text: c.rtt.sock,
		t38: c.ch.t38Requests(), dialog: dialogFns{do: c.dlg.Do, write: c.dlg.WriteRequest}}
	if cont := req.Contact(); cont != nil {
		st.dialog.target = cont.Address
	}
	if cont := req.Contact(); cont != nil {
		c.ref.contact, c.ref.dest, c.ref.send = cont.Address, req.Source(), c.dlg.Do
	}
	c.ch.addStream(st)
	if err := c.dlg.RespondSDP(answer.Marshal()); err != nil {
		c.ch.removeStream(st)
		sess.Close()
		c.closeVideo()
		return err
	}
	c.rtp, c.answered, c.stream = sess, true, st
	c.narrow = codec.Narrow(sess, media.CodecPCMU)
	c.sca, c.undoSCA = c.ch.setAppearance(c.sca, scaActive, "", ""), nil
	return nil
}

// endAppearance frees the appearance of a call of a shared line at the
// end of the call. A call that did not take a held call gives the
// appearance back to the held call.
func (c *call) endAppearance() {
	c.mu.Lock()
	r, undo := c.sca, c.undoSCA
	c.mu.Unlock()
	if undo != nil {
		undo()
		return
	}
	c.ch.setAppearance(r, scaIdle, "", "")
}

// openRTP opens an RTP session on a random even port in the configured
// range. It tries some ports, because other calls use some of them.
//
//   - bind: the local address: the address of the network of the call.
//   - cfg: the session configuration.
func (c *Channel) openRTP(bind netip.Addr, cfg rtp.SessionConfig) (*rtp.Session, error) {
	lo, hi := c.cfg.RTPMin/2, c.cfg.RTPMax/2
	var err error
	for range 32 {
		port := uint16(2 * (lo + rand.IntN(hi-lo+1)))
		var s *rtp.Session
		if s, err = rtp.Listen(netip.AddrPortFrom(bind, port), cfg); err == nil {
			return s, nil
		}
	}
	return nil, err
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
	if c.stream != nil {
		c.ch.removeStream(c.stream)
	}
	if c.rtp != nil {
		c.ch.log.Info("sip: rtp", "id", c.ID(), "stats", c.rtp.Report())
		c.rtp.Close()
	}
	c.closeVideo()
}

// ptOf returns the payload type of a codec, by its name, in a list of
// negotiated codecs, or 0 if it is not in the list. 0 is PCMU, so it is
// never the payload type of telephone-event or comfort noise.
func ptOf(codecs []sdp.Codec, want sdp.Codec) uint8 {
	for _, c := range codecs {
		if strings.EqualFold(c.Name, want.Name) {
			return c.PT
		}
	}
	return 0
}

// sipStatus maps a Q.850 cause code to a SIP response (RFC 3398
// section 8.2.6.1).
func sipStatus(cause int) (int, string) {
	switch cause {
	case 1, 2, 3:
		return 404, "Not Found"
	case 17:
		return 486, "Busy Here"
	case 18, 19, 20, 31:
		return 480, "Temporarily Unavailable"
	case 22:
		return 410, "Gone"
	case 27:
		return 502, "Bad Gateway"
	case 28:
		return 484, "Address Incomplete"
	case 65, 79:
		return 488, "Not Acceptable Here"
	case 102:
		return 504, "Server Time-out"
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

// MediaQuality returns the quality of the RTP that the caller sent
// (module.MediaReporter).
func (c *call) MediaQuality() module.MediaQuality { return rtpQuality(c.rtp) }

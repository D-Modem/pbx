package sip

import (
	"errors"
	"net/netip"
	"strings"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// Video pass-through: a call with a video stream gives its video codecs
// to the outgoing leg. If the far end of the leg accepts video, the
// call answers with the same codecs, and the bridge relays the video
// packets between the two legs. Each leg has a second RTP socket for
// video. D-PBX does not decode video.

// errNoVideo tells that AcceptVideo got codecs that are not in the
// offer, or that the call cannot carry video.
var errNoVideo = errors.New("sip: the offer has no such video codecs")

// videoEnabled tells if the channel relays video (the "video"
// setting; default true).
func (c *Channel) videoEnabled() bool { return c.cfg.Video == nil || *c.cfg.Video }

// videoAllowed tells if a call can carry video. A phone gets plain RTP
// video on its own socket, also when the audio is SRTP: so a call with
// the SRTP setting "required" has no plain video. A browser (WebRTC)
// gets video on the transport of its audio (bundledVideo), encrypted
// with DTLS-SRTP.
//
//   - s: the SDP of the far end, or the offer of D-PBX.
//   - mode: the SRTP setting of the call.
func videoAllowed(s *sdp.Session, mode string) bool {
	return bundledVideo(s) || plainAllowed(s, mode)
}

// plainAllowed tells if a call can carry a stream of plain RTP on its
// own socket: not with the SRTP setting "required", and not to a
// browser (DTLS-SRTP or ICE).
//
//   - s: the SDP of the far end, or the offer of D-PBX.
//   - mode: the SRTP setting of the call.
func plainAllowed(s *sdp.Session, mode string) bool {
	return mode != srtpRequired && !s.DTLS() && s.ICEUfrag == ""
}

// bundledVideo tells if the video of an offer is on the transport of
// its audio: a browser with DTLS-SRTP, ICE, BUNDLE and rtcp-mux.
func bundledVideo(s *sdp.Session) bool {
	return s.Video != nil && s.DTLS() && s.ICEUfrag != "" && s.Bundle && s.MID != "" && s.Video.MID != "" && s.Video.RTCPMux && s.RTCPMux
}

// toModule converts SDP video codecs to module video codecs.
func toModule(in []sdp.VideoCodec) []module.VideoCodec {
	out := make([]module.VideoCodec, len(in))
	for i, c := range in {
		out[i] = module.VideoCodec{PT: c.PT, Name: c.Name, Rate: c.Rate, Fmtp: c.Fmtp, FB: c.FB}
	}
	return out
}

// fromModule converts module video codecs to SDP video codecs.
func fromModule(in []module.VideoCodec) []sdp.VideoCodec {
	out := make([]sdp.VideoCodec, len(in))
	for i, c := range in {
		out[i] = sdp.VideoCodec{PT: c.PT, Name: c.Name, Rate: c.Rate, Fmtp: c.Fmtp, FB: c.FB}
	}
	return out
}

// videoProto returns the transport of a video offer: RTP/AVPF when a
// codec has RTCP feedback (RFC 4585), else RTP/AVP.
func videoProto(codecs []sdp.VideoCodec) string {
	for _, c := range codecs {
		if len(c.FB) > 0 {
			return "RTP/AVPF"
		}
	}
	return sdp.AVP
}

// pickVideo returns the codecs of an offer that match the wanted
// codecs by name and clock rate, in the order of want. The result has
// the payload types and parameters of the offer.
func pickVideo(offer *sdp.Video, want []module.VideoCodec) []sdp.VideoCodec {
	var out []sdp.VideoCodec
	for _, w := range want {
		for _, o := range offer.Codecs {
			if strings.EqualFold(o.Name, w.Name) && o.Rate == w.Rate && (o.PT == w.PT || o.Fmtp == w.Fmtp) {
				out = append(out, o)
				break
			}
		}
	}
	return out
}

// videoAnswer returns the video section of an answer.
//
//   - offer: the video stream of the offer.
//   - local: the address of the local video socket.
//   - codecs: the accepted codecs.
func videoAnswer(offer *sdp.Video, local netip.AddrPort, codecs []sdp.VideoCodec) *sdp.Video {
	return &sdp.Video{Index: offer.Index, Addr: local, Proto: offer.Proto, Codecs: codecs,
		SendRecv: answerDirection(offer.SendRecv), RTCPMux: offer.RTCPMux, MID: offer.MID}
}

// openVideo opens the video socket of a call.
//
//   - bind: the local address.
//   - remote: the video address of the far end.
//   - latch: learn the address of the far end from its first packet.
//   - dscp: the DSCP value of the video packets.
func (c *Channel) openVideo(bind netip.Addr, remote netip.AddrPort, latch bool, dscp int) (*rtp.Session, error) {
	return c.openRTP(bind, rtp.SessionConfig{Remote: remote, Latch: latch, DSCP: dscp})
}

// VideoCodecs returns the video codecs of the offer before Answer, and
// the accepted codecs after it (module.Video).
func (c *call) VideoCodecs() []module.VideoCodec {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answered {
		if c.video == nil && c.bundled == nil {
			return nil
		}
		return toModule(c.videoCodecs)
	}
	if c.offer.Video == nil || !c.ch.videoEnabled() || !videoAllowed(c.offer, c.srtp) {
		return nil
	}
	return toModule(c.offer.Video.Codecs)
}

// AcceptVideo makes Answer accept the video stream with the codecs of
// the offer that match codecs (module.VideoCall).
func (c *call) AcceptVideo(codecs []module.VideoCodec) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offer.Video == nil || !c.ch.videoEnabled() || !videoAllowed(c.offer, c.srtp) {
		return errNoVideo
	}
	picked := pickVideo(c.offer.Video, codecs)
	if len(picked) == 0 {
		return errNoVideo
	}
	c.videoCodecs = picked
	return nil
}

// VideoMedia returns the video packets of the call, or nil
// (module.Video).
func (c *call) VideoMedia() media.PacketEndpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.bundled != nil:
		return c.bundled
	case c.video == nil:
		return nil
	}
	return c.video
}

// answerVideo opens the video socket and adds the video stream to the
// answer, if AcceptVideo chose codecs. A browser gets its video on the
// socket of the audio. c.mu is held.
//
//   - sess: the audio of the call.
func (c *call) answerVideo(answer *sdp.Session, sess *rtp.Session) error {
	if len(c.videoCodecs) == 0 || c.offer.Video == nil || !videoAllowed(c.offer, c.srtp) {
		c.videoCodecs = nil
		return nil
	}
	if bundledVideo(c.offer) {
		pts := make([]uint8, len(c.videoCodecs))
		for i, vc := range c.videoCodecs {
			pts[i] = vc.PT
		}
		answer.Video = videoAnswer(c.offer.Video, answer.Addr, c.videoCodecs)
		answer.Video.Bundled = true
		pts = append(pts, c.answerGrid(answer)...)
		c.bundled = sess.Bundle(pts)
		return nil
	}
	v, err := c.ch.openVideo(c.ep.bind, c.offer.Video.Addr, !c.trusted, c.marks.video)
	if err != nil {
		return err
	}
	c.video = v
	c.ch.tapRTP(v, c.ID())
	answer.Video = videoAnswer(c.offer.Video, netip.AddrPortFrom(c.local, v.LocalAddr().Port()), c.videoCodecs)
	return nil
}

// closeVideo closes the video and text sockets of the call. c.mu is
// held.
func (c *call) closeVideo() {
	closeRTP(c.video)
	c.rtt.close()
}

// offerVideo opens the video socket of a leg and adds the video stream
// to its offer, if opts has video codecs and the offer is plain RTP.
// It returns nil when the leg offers no video.
//
//   - offer: the offer, with its audio stream.
//   - local: the local address of the offer.
//   - mode: the SRTP setting of the leg.
//   - dscp: the DSCP value of the video packets.
func (c *Channel) offerVideo(opts module.DialOptions, offer *sdp.Session, ep *endpoint, latch bool, mode string, dscp int) *rtp.Session {
	if len(opts.Video) == 0 || !c.videoEnabled() || !videoAllowed(offer, mode) || ep.webRTC() {
		return nil
	}
	v, err := c.openVideo(ep.bind, netip.AddrPort{}, latch, dscp)
	if err != nil {
		c.log.Info("sip: no video socket", "err", err)
		return nil
	}
	codecs := fromModule(opts.Video)
	offer.Video = &sdp.Video{Index: offer.Index + 1, Addr: netip.AddrPortFrom(offer.Addr.Addr(), v.LocalAddr().Port()),
		Proto: videoProto(codecs), Codecs: codecs, RTCPMux: true}
	return v
}

// answeredVideo starts the video of a leg from the answer. It closes
// the socket and returns nil if the far end refused video.
//
//   - v: the video socket of the offer; nil if the leg offered no video.
//   - sent: the offer; its video codecs become the ones of the answer.
func answeredVideo(v *rtp.Session, sent *sdp.Session, answer *sdp.Session) (*rtp.Session, []sdp.VideoCodec) {
	if v == nil {
		return nil, nil
	}
	if answer.Video == nil || sent.Video == nil || answer.Video.Index != sent.Video.Index {
		v.Close()
		sent.Video = nil
		return nil, nil
	}
	v.SetRemote(answer.Video.Addr)
	next := *sent.Video
	next.Codecs = answer.Video.Codecs
	sent.Video = &next
	return v, answer.Video.Codecs
}

// VideoCodecs returns the video codecs of the answer, or nil
// (module.Video).
func (l *leg) VideoCodecs() []module.VideoCodec {
	if l.video == nil {
		return nil
	}
	return toModule(l.videoCodecs)
}

// VideoMedia returns the video packets of the leg, or nil
// (module.Video).
func (l *leg) VideoMedia() media.PacketEndpoint {
	if l.video == nil {
		return nil
	}
	return l.video
}

// reofferVideo answers the video stream of a new offer from the far
// end: it moves the video to the new address, or stops it. s.mu is
// held.
//
//   - next: the new answer; its Video changes.
func (s *stream) reofferVideo(offer *sdp.Session, next *sdp.Session) {
	if s.local.Video == nil || (s.video == nil && !s.local.Video.Bundled) {
		return
	}
	v := *s.local.Video
	if offer.Video == nil {
		v.Addr = netip.AddrPortFrom(v.Addr.Addr(), 0) // the far end stopped the video
		v.Bundled = false
		next.Video, next.More = &v, nil
		return
	}
	if v.Bundled {
		v.Addr = next.Addr // the video follows the audio
		next.More = followAudio(s.local.More, next.Addr)
	} else if a := offer.Video.Addr; a.IsValid() && !a.Addr().IsUnspecified() {
		s.video.Move(a)
	}
	v.SendRecv = answerDirection(offer.Video.SendRecv)
	next.Video = &v
}

// closeRTP closes sockets that can be nil.
func closeRTP(socks ...*rtp.Session) {
	for _, s := range socks {
		if s != nil {
			s.Close()
		}
	}
}

// The calls and legs of SIP can carry video.
var (
	_ module.VideoGrid = (*call)(nil)
	_ module.Video     = (*leg)(nil)
)

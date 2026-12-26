package sip

import (
	"errors"
	"net/netip"
	"strings"
	"sync"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// stream is the negotiated audio of an answered call or leg. A
// re-INVITE or an UPDATE from the far end changes it: the far end can
// move its RTP address, or put the call on hold and take it off hold.
// The codec cannot change during the call.
type stream struct {
	mu    sync.Mutex
	id    string     // the dialog ID
	ep    *endpoint  // the SIP socket of the dialog
	cseq  uint32     // the CSeq of the last request from the far end; 0 if none yet
	peer  netip.Addr // the IP address of the far end at the start of the call
	rtp   *rtp.Session
	codec sdp.Codec    // the media codec of the call
	local *sdp.Session // the last SDP that D-PBX sent
	ref   *referable   // the transfer part of the call or leg; nil if none
	// remoteKey is the SRTP key and salt of the far end; nil for plain
	// RTP.
	remoteKey []byte
	ice       *ice.Agent // nil if the call does not use ICE
	remoteFP  string     // the DTLS fingerprint of the far end; empty without DTLS-SRTP

	// T.38 pass-through (t38.go).
	t38    chan module.T38Switch // the requests of the far end to the bridge; nil if T.38 is off
	fax    bool                  // the stream changed to T.38
	dialog dialogFns             // sends re-INVITEs to the far end

	video *rtp.Session // the video socket; nil without video (video.go)
	text  *rtp.Session // the text socket; nil without text (rtt.go)
}

// checkCSeq records the CSeq of a request from the far end. It must be
// higher than the CSeq of the last request (RFC 3261 section 12.2.2).
// s.mu is held.
func (s *stream) checkCSeq(cseq uint32) error {
	if s.cseq != 0 && cseq <= s.cseq {
		return errOldCSeq
	}
	s.cseq = cseq
	return nil
}

// errCodecChange tells that a new offer does not have the codec of the
// call.
var errCodecChange = errors.New("sip: the new offer does not have the codec of the call")

// errOldCSeq tells that a request is older than the last request of the
// dialog.
var errOldCSeq = errors.New("sip: the CSeq is not higher than the last one")

// reoffer applies a new offer from the far end and returns the answer.
// If the offer is not acceptable, nothing changes.
//
//   - cseq: the CSeq number of the request. It must be higher than the
//     number of the last request (RFC 3261 section 12.2.2).
//   - offer: the new SDP offer, or nil for a request with no SDP. Then
//     the answer is the current SDP, which the far end takes as an
//     offer.
func (s *stream) reoffer(cseq uint32, offer *sdp.Session) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkCSeq(cseq); err != nil {
		return nil, err
	}
	if offer == nil {
		return s.local.Marshal(), nil
	}
	if s.fax {
		return nil, errNoT38 // no change back to audio after T.38
	}
	if !hasCodec(offer, s.codec) {
		return nil, errCodecChange
	}
	crypto, rekeyed, err := s.rekey(offer)
	if err != nil {
		return nil, err
	}
	// An address of 0.0.0.0 is the hold of RFC 2543: do not send. With
	// ICE, it only tells that the address is not known yet.
	held := offer.Addr.Addr().IsUnspecified() && s.ice == nil
	if !held && offer.Addr.IsValid() && !offer.Addr.Addr().IsUnspecified() {
		s.rtp.Move(offer.Addr)
	}
	dir := answerDirection(offer.SendRecv)
	s.rtp.SetSending(!held && (dir == "sendrecv" || dir == "sendonly"))
	// The far end holds the call when it will not receive: the other
	// side of a bridge then gets music on hold.
	s.rtp.SetHeld(held || offer.SendRecv == "sendonly" || offer.SendRecv == "inactive")

	next := *s.local
	next.SendRecv, next.Crypto = dir, crypto
	restarted := s.restartICE(offer, &next)
	s.reofferVideo(offer, &next)
	s.reofferText(offer, &next)
	if next.SendRecv != s.local.SendRecv || rekeyed || restarted {
		next.Version = version(s.local) + 1 // RFC 3264 section 8: a changed SDP has a new version
	}
	s.local = &next
	return next.Marshal(), nil
}

// version returns the session version of an SDP, as Marshal writes it.
func version(s *sdp.Session) uint64 {
	if s.Version == 0 {
		return s.ID
	}
	return s.Version
}

// hasCodec tells if an offer has a codec with the same payload type,
// name and rate.
func hasCodec(offer *sdp.Session, want sdp.Codec) bool {
	for _, c := range offer.Codecs {
		if c.PT == want.PT && c.Rate == want.Rate && strings.EqualFold(c.Name, want.Name) {
			return true
		}
	}
	return false
}

// answerDirection returns the direction of an answer to an offer with
// direction dir (RFC 3264 section 6.1).
func answerDirection(dir string) string {
	switch dir {
	case "sendonly":
		return "recvonly"
	case "recvonly":
		return "sendonly"
	case "inactive":
		return "inactive"
	}
	return "sendrecv"
}

// addStream records the stream of an answered call or leg, so that
// onReinvite finds it by its dialog ID.
func (c *Channel) addStream(s *stream) { c.streams.Store(s.id, s) }

// removeStream forgets the stream of a call or leg that ended.
func (c *Channel) removeStream(s *stream) { c.streams.CompareAndDelete(s.id, s) }

// findStream returns the stream of an in-dialog request. D-PBX is the
// server (UAS) of an incoming call and the client (UAC) of a leg, so
// the dialog ID has the tags in a different order.
func (c *Channel) findStream(req *sip.Request) (*stream, bool) {
	for _, id := range dialogIDs(req) {
		if v, ok := c.streams.Load(id); ok {
			return v.(*stream), true
		}
	}
	return nil, false
}

// dialogIDs returns the possible dialog IDs of an in-dialog request.
func dialogIDs(req *sip.Request) []string {
	var ids []string
	if id, err := sip.DialogIDFromRequestUAS(req); err == nil {
		ids = append(ids, id)
	}
	if id, err := sip.DialogIDFromRequestUAC(req); err == nil {
		ids = append(ids, id)
	}
	return ids
}

// onReinvite handles a re-INVITE (onInvite gives it) or an UPDATE (RFC
// 3311) in an answered dialog.
func (c *Channel) onReinvite(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	s, ok := c.findStream(req)
	if !ok {
		// A request in an early dialog, before the answer, or for a
		// dialog that ended.
		c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
		return
	}
	// Only the far end of the call, or a trunk, can move the media.
	// A trunk can send from another of its servers.
	if src := sourceAddr(req.Source()); src != s.peer {
		if _, trusted := c.source(req.Source()); !trusted {
			c.respond(req, tx, 403, "Forbidden")
			return
		}
	}
	var offer *sdp.Session
	if len(req.Body()) > 0 {
		var err error
		if offer, err = sdp.Parse(req.Body()); err != nil {
			c.respond(req, tx, 488, "Not Acceptable Here")
			return
		}
	}
	var body []byte
	var err error
	if offer != nil && offer.Image != nil {
		// A change to T.38 fax.
		s.mu.Lock()
		err = s.checkCSeq(req.CSeq().SeqNo)
		s.mu.Unlock()
		if err == nil {
			// The other leg must answer first: that can take some
			// seconds.
			c.respond(req, tx, 100, "Trying")
			body, err = s.faxOffer(c.ctx, offer)
		}
	} else {
		body, err = s.reoffer(req.CSeq().SeqNo, offer)
	}
	if errors.Is(err, errOldCSeq) {
		c.respond(req, tx, 500, "Server Internal Error") // RFC 3261 section 12.2.2
		return
	}
	if err != nil {
		c.log.Info("sip: re-INVITE refused", "id", req.CallID().Value(), "err", err)
		c.respond(req, tx, 488, "Not Acceptable Here")
		return
	}
	c.holdAppearance(req.CallID().Value(), offer)
	res := sip.NewResponseFromRequest(req, 200, "OK", body)
	res.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	res.AppendHeader(ep.contactHeader())
	if err := tx.Respond(res); err != nil {
		c.log.Debug("sip: re-INVITE response", "err", err)
	}
}

// sourceAddr returns the IP address of a "host:port" source, or the
// zero Addr.
func sourceAddr(src string) netip.Addr {
	ap, err := netip.ParseAddrPort(src)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

// inDialog tells if a request has a To tag, which marks a request in a
// dialog.
func inDialog(req *sip.Request) bool {
	to := req.To()
	if to == nil {
		return false
	}
	_, ok := to.Params.Get("tag")
	return ok
}

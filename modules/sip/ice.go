package sip

import (
	"net/netip"

	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// iceEnabled tells if the channel answers ICE (the "ice" setting;
// default true).
func (c *Channel) iceEnabled() bool { return c.cfg.ICE == nil || *c.cfg.ICE }

// answerICE starts ICE-lite for an offer with ICE. It returns nil if
// the offer has no ICE, has bad credentials, or is from another lite
// agent (two lite agents cannot do ICE, RFC 8445 section 6.1.1).
//
//   - on: the "ice" setting.
//   - offer: the SDP offer.
func answerICE(on bool, offer *sdp.Session) (*ice.Agent, ice.Credentials) {
	remote := ice.Credentials{Ufrag: offer.ICEUfrag, Pwd: offer.ICEPwd}
	if !on || offer.ICELite || !remote.Valid() {
		return nil, ice.Credentials{}
	}
	local := ice.NewCredentials()
	return ice.New(local, remote), local
}

// setICE puts the ICE attributes of D-PBX in an answer: ice-lite, the
// credentials and one host candidate, the address of the media.
//
//   - answer: the SDP answer, with its address set.
//   - local: the credentials of D-PBX.
//   - offer: the offer; the answer has rtcp-mux if the offer has it.
func setICE(answer *sdp.Session, local ice.Credentials, offer *sdp.Session) {
	answer.ICELite, answer.ICEUfrag, answer.ICEPwd = true, local.Ufrag, local.Pwd
	answer.Candidates = []sdp.Candidate{{Foundation: "1", Priority: sdp.HostPriority(), Addr: answer.Addr, Type: "host"}}
	answer.RTCPMux = offer.RTCPMux
}

// remoteAddr returns the address to send the media to before a
// nomination. It is the address of the c= and m= lines, or, if that is
// not given (0.0.0.0, as with trickle ICE), the candidate with the
// highest priority.
//
//   - offer: the SDP of the far end.
func remoteAddr(offer *sdp.Session) netip.AddrPort {
	if !offer.Addr.Addr().IsUnspecified() || offer.ICEUfrag == "" {
		return offer.Addr
	}
	var best sdp.Candidate
	for _, c := range offer.Candidates {
		if c.Priority > best.Priority && !c.Addr.Addr().IsUnspecified() {
			best = c
		}
	}
	return best.Addr // not valid if there is no candidate: nothing is sent before the nomination
}

// restartICE applies the ICE part of a new offer in a call (a
// re-INVITE). A new ice-ufrag of the far end is an ICE restart: D-PBX
// makes new credentials too (RFC 8445 section 9).
//
//   - offer: the new SDP offer.
//   - next: the next SDP of D-PBX; restartICE sets its ICE attributes.
//
// It returns true if the credentials of D-PBX changed. The caller holds
// s.mu.
func (s *stream) restartICE(offer, next *sdp.Session) bool {
	if s.ice == nil {
		return false
	}
	remote := ice.Credentials{Ufrag: offer.ICEUfrag, Pwd: offer.ICEPwd}
	if remote.Ufrag == "" || remote == s.ice.Remote() || !remote.Valid() {
		return false
	}
	local := ice.NewCredentials()
	s.ice.Restart(local, remote)
	next.ICEUfrag, next.ICEPwd = local.Ufrag, local.Pwd
	return true
}

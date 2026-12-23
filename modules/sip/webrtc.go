package sip

import (
	"errors"
	"net/netip"

	"github.com/D-Modem/pbx/protocol/dtlssrtp"
	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// webRTCProto is the transport of WebRTC media (RFC 8829 section 5.1.2).
const webRTCProto = "UDP/TLS/RTP/SAVPF"

// errNotWebRTC tells that the answer of a browser has no DTLS-SRTP or
// no ICE.
var errNotWebRTC = errors.New("sip: the answer has no DTLS-SRTP or no ICE")

// setWebRTCOffer makes an offer to a browser: DTLS-SRTP with the role
// actpass, ICE-lite with one host candidate, rtcp-mux, and a BUNDLE
// group with the audio stream. It returns the ICE credentials of
// D-PBX.
//
//   - offer: the offer, with its address and codecs set.
func setWebRTCOffer(offer *sdp.Session) (ice.Credentials, error) {
	_, fp, err := dtlssrtp.Certificate()
	if err != nil {
		return ice.Credentials{}, err
	}
	creds := ice.NewCredentials()
	offer.Proto, offer.Fingerprint, offer.Setup, offer.Crypto = webRTCProto, fp, "actpass", nil
	offer.ICELite, offer.ICEUfrag, offer.ICEPwd, offer.RTCPMux = true, creds.Ufrag, creds.Pwd, true
	offer.Candidates = []sdp.Candidate{{Foundation: "1", Priority: sdp.HostPriority(), Addr: offer.Addr, Type: "host"}}
	offer.MID, offer.Bundle = "0", true
	return creds, nil
}

// startWebRTC applies the answer of a browser to the RTP session: the
// ICE checker and the DTLS-SRTP transport. The role of D-PBX is the
// opposite of the a=setup of the answer.
//
//   - sess: the RTP session of the call.
//   - local: the ICE credentials of the offer.
//   - answer: the SDP answer.
//
// It returns the ICE agent and the fingerprint of the browser.
func startWebRTC(sess *rtp.Session, local ice.Credentials, answer *sdp.Session) (*ice.Agent, string, error) {
	remote := ice.Credentials{Ufrag: answer.ICEUfrag, Pwd: answer.ICEPwd}
	if !answer.DTLS() || !remote.Valid() {
		return nil, "", errNotWebRTC
	}
	fp, err := dtlssrtp.ParseFingerprint(answer.Fingerprint)
	if err != nil {
		return nil, "", err
	}
	role := dtlssrtp.Server // the answer is active: the browser starts the handshake
	if answer.Setup == "passive" {
		role = dtlssrtp.Client
	}
	tr := dtlssrtp.New(fp, role, sess.WritePacket)
	sess.SetCipher(tr)
	sess.SetDTLS(tr)
	agent := ice.New(local, remote)
	sess.SetChecker(agent)
	if role == dtlssrtp.Client {
		tr.Start(netip.AddrPort{}) // to the media address, which follows ICE
	}
	return agent, fp, nil
}

package sip

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"

	"github.com/D-Modem/pbx/protocol/dtlssrtp"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/protocol/srtp"
)

// The values of the "srtp" settings of the channel and of a trunk.
const (
	srtpOff      = "off"      // plain RTP only; an RTP/SAVP offer gets 488
	srtpOptional = "optional" // answer SRTP when the offer has a key; offer plain RTP
	srtpRequired = "required" // offer SRTP only; a call with no SRTP gets 488
)

// errNoSRTP tells that an offer or answer does not agree with the SRTP
// setting: SRTP is required and the other side has no usable key, or
// SRTP is off and the other side offers RTP/SAVP.
var errNoSRTP = errors.New("sip: the SRTP setting does not agree with the SDP")

// checkSRTPMode checks an "srtp" setting.
//
//   - mode: the setting; empty is the default.
func checkSRTPMode(mode string) error {
	switch mode {
	case "", srtpOff, srtpOptional, srtpRequired:
		return nil
	}
	return fmt.Errorf("srtp %q: use off, optional or required", mode)
}

// srtpMode returns the SRTP setting of a call: the setting of the trunk
// if it has one, otherwise the setting of the channel.
//
//   - t: the trunk of the call, or nil for a phone.
func (c *Channel) srtpMode(t *trunk) string {
	mode := c.cfg.SRTP
	if t != nil && t.cfg.SRTP != "" {
		mode = t.cfg.SRTP
	}
	if mode == "" {
		return srtpOptional
	}
	return mode
}

// usableCrypto returns the first a=crypto line of an SDP that D-PBX can
// use, or nil.
func usableCrypto(s *sdp.Session) *sdp.Crypto {
	for i, c := range s.Crypto {
		if srtp.Supported(c.Suite) && len(c.Key) == srtp.KeyLen {
			return &s.Crypto[i]
		}
	}
	return nil
}

// checkOffer tells if an SRTP setting accepts an offer. A refused offer
// gets 488.
//
//   - mode: the SRTP setting of the call.
//   - offer: the SDP offer.
func checkOffer(mode string, offer *sdp.Session) error {
	switch {
	case mode == srtpOff && offer.SecureProto():
		return errNoSRTP
	case mode == srtpOff:
		return nil
	case offer.DTLS():
		if _, err := dtlssrtp.ParseFingerprint(offer.Fingerprint); err != nil {
			return errNoSRTP
		}
		return nil
	case usableCrypto(offer) != nil:
		return nil
	case offer.SecureProto() || mode == srtpRequired:
		return errNoSRTP
	}
	return nil
}

// answerSRTP makes the SRTP part of an answer. It returns no crypto
// line and no cipher for a plain RTP call. Call checkOffer first.
//
//   - mode: the SRTP setting of the call.
//   - offer: the SDP offer.
func answerSRTP(mode string, offer *sdp.Session) (*sdp.Crypto, rtp.Cipher, error) {
	remote := usableCrypto(offer)
	if mode == srtpOff || remote == nil || offer.DTLS() {
		return nil, nil, nil
	}
	local := &sdp.Crypto{Tag: remote.Tag, Suite: remote.Suite, Key: srtp.NewKey()}
	ciph, err := srtp.New(local.Suite, local.Key, remote.Key)
	if err != nil {
		return nil, nil, err
	}
	return local, ciph, nil
}

// offerSRTP returns the a=crypto lines of an offer: one line with its
// own key for each suite, or none if SRTP is not required.
//
//   - mode: the SRTP setting of the call.
func offerSRTP(mode string) []sdp.Crypto {
	if mode != srtpRequired {
		return nil
	}
	out := make([]sdp.Crypto, len(srtp.Suites))
	for i, suite := range srtp.Suites {
		out[i] = sdp.Crypto{Tag: i + 1, Suite: suite, Key: srtp.NewKey()}
	}
	return out
}

// answeredSRTP reads the SRTP part of the answer to an offer from
// D-PBX. It returns the crypto line of the offer that the answer
// selected, with its cipher, or nothing for a plain RTP call.
//
//   - offered: the a=crypto lines of the offer.
//   - answer: the SDP answer.
func answeredSRTP(offered []sdp.Crypto, answer *sdp.Session) (*sdp.Crypto, rtp.Cipher, error) {
	if len(offered) == 0 {
		return nil, nil, nil
	}
	remote := usableCrypto(answer)
	if remote == nil {
		return nil, nil, errNoSRTP
	}
	for i, o := range offered {
		if o.Tag == remote.Tag && o.Suite == remote.Suite {
			ciph, err := srtp.New(o.Suite, o.Key, remote.Key)
			return &offered[i], ciph, err
		}
	}
	return nil, nil, errNoSRTP
}

// rekey applies the SRTP part of a new offer in a call (a re-INVITE).
// A DTLS-SRTP call must keep the certificate of the far end.
// A plain call stays plain; a secure call must stay secure. When the
// far end changes its key, D-PBX makes a new key too, so that it never
// starts a new cipher with an old key.
//
//   - offer: the new SDP offer.
//
// It returns the crypto lines of the answer and true if they changed.
// The caller holds s.mu.
func (s *stream) rekey(offer *sdp.Session) ([]sdp.Crypto, bool, error) {
	if s.local.Fingerprint != "" {
		// DTLS-SRTP: the keys stay. A new certificate needs a new
		// handshake, which D-PBX does not do in a call.
		if fp, err := dtlssrtp.ParseFingerprint(offer.Fingerprint); err != nil || fp != s.remoteFP {
			return nil, false, errNoSRTP
		}
		return nil, false, nil
	}
	if len(s.local.Crypto) == 0 {
		if offer.SecureProto() {
			return nil, false, errNoSRTP
		}
		return nil, false, nil
	}
	cur := s.local.Crypto[0]
	for _, c := range offer.Crypto {
		if c.Suite != cur.Suite || len(c.Key) != srtp.KeyLen {
			continue
		}
		if c.Tag == cur.Tag && bytes.Equal(c.Key, s.remoteKey) {
			return s.local.Crypto, false, nil
		}
		next := sdp.Crypto{Tag: c.Tag, Suite: c.Suite, Key: srtp.NewKey()}
		ciph, err := srtp.New(next.Suite, next.Key, c.Key)
		if err != nil {
			return nil, false, err
		}
		s.rtp.SetCipher(ciph)
		s.remoteKey = c.Key
		return []sdp.Crypto{next}, true, nil
	}
	return nil, false, errNoSRTP
}

// answerDTLS makes the DTLS-SRTP part of an answer (RFC 5763) for an
// offer with DTLS. It returns nil for another offer. D-PBX takes the
// passive role, so that the far end starts the handshake after ICE,
// unless the offer is passive. Call checkOffer first.
//
//   - mode: the SRTP setting of the call.
//   - offer: the SDP offer.
//   - answer: the SDP answer; answerDTLS sets its DTLS attributes.
//   - write: sends a packet on the RTP socket of the call.
func answerDTLS(mode string, offer, answer *sdp.Session, write func([]byte, netip.AddrPort) error) (*dtlssrtp.Transport, error) {
	if mode == srtpOff || !offer.DTLS() {
		return nil, nil
	}
	remote, err := dtlssrtp.ParseFingerprint(offer.Fingerprint)
	if err != nil {
		return nil, err
	}
	_, local, err := dtlssrtp.Certificate()
	if err != nil {
		return nil, err
	}
	role, setup := dtlssrtp.Server, "passive"
	if offer.Setup == "passive" {
		role, setup = dtlssrtp.Client, "active"
	}
	answer.Proto, answer.Fingerprint, answer.Setup = offer.Proto, local, setup
	tr := dtlssrtp.New(remote, role, write)
	if role == dtlssrtp.Client {
		// No address: the packets go to the media address of the
		// session, which follows the ICE nomination.
		tr.Start(netip.AddrPort{})
	}
	return tr, nil
}

package h323

import (
	"net/netip"
	"slices"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/h323"
	"github.com/D-Modem/pbx/protocol/per"
)

// perNull is the NULL value of the Fast Start proposals.
var perNull per.Null

// sessionAudio is the RTP session ID of the audio in H.225.0.
const sessionAudio = 1

// framesG711 is the size of G.711 packets that D-PBX can take, in
// milliseconds. D-PBX sends packets of 20 ms.
const framesG711 = 20

// audioCap makes the H.245 audio capability of a codec.
//
//   - cd: the codec.
func audioCap(cd codec) *h323.AudioCapability {
	n := framesG711
	if cd.name == "PCMA" {
		return &h323.AudioCapability{G711Alaw64k: &n}
	}
	return &h323.AudioCapability{G711Ulaw64k: &n}
}

// codecOf gives the codec of an audio capability, if D-PBX has it.
//
//   - a: the capability; it can be nil.
func codecOf(a *h323.AudioCapability) (codec, bool) {
	switch {
	case a == nil:
	case a.G711Ulaw64k != nil:
		return codecs["PCMU"], true
	case a.G711Alaw64k != nil:
		return codecs["PCMA"], true
	}
	return codec{}, false
}

// offer gives the codecs of D-PBX that are in formats, in the order of
// formats. Empty formats gives all codecs of D-PBX.
//
//   - formats: the formats of the other leg.
func (k *call) offer(formats []media.Format) []codec {
	if len(formats) == 0 {
		return slices.Clone(k.c.prefer)
	}
	var out []codec
	for _, f := range formats {
		for _, cd := range k.c.prefer {
			if cd.format.Codec == f.Codec && !slices.ContainsFunc(out, func(o codec) bool { return o.name == cd.name }) {
				out = append(out, cd)
			}
		}
	}
	return out
}

// h2250 makes H.225.0 logical channel parameters for the audio.
//
//   - media: the RTP address, or nil.
//   - control: the RTCP address, or nil.
func h2250(media, control *h323.Address) *h323.H2250Parameters {
	return &h323.H2250Parameters{SessionID: sessionAudio, MediaChannel: media, MediaControlChannel: control}
}

// fastOffer makes the Fast Start proposals of an outgoing call: for
// each codec, a channel from D-PBX and a channel to D-PBX.
//
//   - cds: the codecs, in order of preference.
func (k *call) fastOffer(cds []codec) [][]byte {
	var list [][]byte
	rtcp := h323.MediaAddr(k.rtcp())
	n := 0
	for _, cd := range cds {
		n++
		tx := h323.OpenLogicalChannel{Channel: n, Forward: h323.ForwardParameters{
			DataType:  h323.DataType{Audio: audioCap(cd)},
			Multiplex: h323.MultiplexParameters{H2250: h2250(nil, rtcp)}}}
		n++
		rx := h323.OpenLogicalChannel{Channel: n, Forward: h323.ForwardParameters{
			DataType:  h323.DataType{Null: &perNull},
			Multiplex: h323.MultiplexParameters{None: &perNull}},
			Reverse: &h323.ReverseParameters{DataType: h323.DataType{Audio: audioCap(cd)},
				Multiplex: &h323.ReverseMultiplex{H2250: h2250(h323.MediaAddr(k.local), rtcp)}}}
		list = append(list, k.encode(&tx), k.encode(&rx))
	}
	return list
}

// answerFast takes the Fast Start answer of the endpoint to an
// outgoing call, once.
//
//   - list: the fastStart of a message; nil if none.
func (k *call) answerFast(list [][]byte) {
	if !k.outgoing || len(list) == 0 || k.fastOK.Load() {
		return
	}
	var rx, tx *codec
	var remote netip.AddrPort
	for _, olc := range h323.FastStart(list) {
		if cd, ok := codecOf(olc.Forward.DataType.Audio); ok {
			// The channel from D-PBX: the endpoint gives its RTP
			// address.
			if p := olc.Forward.Multiplex.H2250; p != nil {
				remote = p.MediaChannel.AddrPort()
			}
			tx = &cd
		}
		if olc.Reverse != nil {
			if cd, ok := codecOf(olc.Reverse.DataType.Audio); ok {
				rx = &cd
			}
		}
	}
	if tx == nil && rx == nil {
		return
	}
	// One RTP session has one codec: the codec that the endpoint
	// sends.
	cd := rx
	if cd == nil {
		cd = tx
	}
	if tx != nil && rx != nil && tx.name != rx.name {
		k.log.Warn("h323: the endpoint chose two codecs", "send", tx.name, "receive", rx.name)
	}
	k.sess.Configure(cd.format, cd.pt, 0, 0, remote)
	k.ctl.codec = *cd
	k.fastOK.Store(true)
	k.log.Debug("h323: fast start", "codec", cd.name)
}

// pickFast chooses the codec of an incoming call from its Fast Start
// proposals: the first codec of D-PBX that the endpoint can send.
//
//   - olcs: the proposals.
func (k *call) pickFast(olcs []h323.OpenLogicalChannel) (codec, bool) {
	for _, cd := range k.c.prefer {
		for _, olc := range olcs {
			if got, ok := codecOf(olc.Forward.DataType.Audio); ok && got.name == cd.name {
				return cd, true
			}
		}
	}
	return codec{}, false
}

// fastAnswer makes the Fast Start answer of an incoming call: the
// proposals of the codec, with the addresses of D-PBX. It also takes
// the RTP address of the endpoint.
//
//   - olcs: the proposals.
//   - cd: the codec.
func (k *call) fastAnswer(olcs []h323.OpenLogicalChannel, cd codec) [][]byte {
	var list [][]byte
	rtcp := h323.MediaAddr(k.rtcp())
	var haveRx, haveTx bool
	for _, olc := range olcs {
		if got, ok := codecOf(olc.Forward.DataType.Audio); ok && got.name == cd.name && !haveRx {
			// The channel to D-PBX: give the RTP address of D-PBX.
			haveRx = true
			p := olc.Forward.Multiplex.H2250
			if p == nil {
				p = h2250(nil, nil)
				olc.Forward.Multiplex = h323.MultiplexParameters{H2250: p}
			}
			p.MediaChannel, p.MediaControlChannel = h323.MediaAddr(k.local), rtcp
			list = append(list, k.encode(&olc))
			continue
		}
		if olc.Reverse == nil || haveTx {
			continue
		}
		if got, ok := codecOf(olc.Reverse.DataType.Audio); ok && got.name == cd.name {
			// The channel from D-PBX: the endpoint gives its RTP
			// address.
			haveTx = true
			if m := olc.Reverse.Multiplex; m != nil && m.H2250 != nil {
				if a := m.H2250.MediaChannel.AddrPort(); a.IsValid() {
					k.sess.SetRemote(a)
				}
				m.H2250.MediaControlChannel = rtcp
			}
			list = append(list, k.encode(&olc))
		}
	}
	return list
}

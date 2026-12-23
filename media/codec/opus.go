package codec

import (
	"github.com/pion/opus"

	"github.com/D-Modem/pbx/media"
)

func init() { registry[media.CodecOpus] = opusCodec{} }

// opusCodec is Opus. The decoder gives 8 kHz audio; the encoder makes
// narrowband SILK packets from 8 kHz audio, which is all that G.711
// carries.
type opusCodec struct{}

// opusMaxSamples is 120 ms at 8 kHz, the longest Opus packet.
const opusMaxSamples = 960

// NewDecoder returns an Opus decoder to 8 kHz mono.
func (opusCodec) NewDecoder() (Decoder, error) {
	d, err := opus.NewDecoderWithOutput(8000, 1)
	if err != nil {
		return nil, err
	}
	return &opusDec{d: d}, nil
}

// NewEncoder returns an Opus encoder from 8 kHz mono.
func (opusCodec) NewEncoder() (Encoder, error) {
	e, err := opus.NewEncoder()
	if err != nil {
		return nil, err
	}
	return opusEnc{e}, nil
}

// ClockScale is 6: the Opus clock is 48000 Hz.
func (opusCodec) ClockScale() uint32 { return 6 }

// opusDec decodes one direction.
type opusDec struct{ d opus.Decoder }

// Decode appends the samples of a packet.
func (d *opusDec) Decode(dst []int16, payload []byte) ([]int16, error) {
	n := len(dst)
	dst = append(dst, make([]int16, opusMaxSamples)...)
	m, err := d.d.DecodeToInt16(payload, dst[n:])
	if err != nil {
		return dst[:n], err
	}
	return dst[:n+m], nil
}

// opusEnc encodes one direction.
type opusEnc struct{ e *opus.Encoder }

// Encode appends a narrowband SILK packet of 20, 40 or 60 ms.
func (e opusEnc) Encode(dst []byte, pcm []int16) ([]byte, error) {
	n := len(dst)
	dst = append(dst, make([]byte, media.MaxPayload)...)
	m, err := e.e.EncodeSILK(pcm, opus.BandwidthNarrowband, dst[n:])
	if err != nil {
		return dst[:n], err
	}
	return dst[:n+m], nil
}

package codec

import (
	"github.com/gotranspile/g722"

	"github.com/D-Modem/pbx/media"
)

func init() { registry[media.CodecG722] = g722Codec{} }

// g722Codec is G.722 at 64 kbit/s. The encoder and the decoder work at
// 8 kHz: the G.722 filters drop or add the upper band.
type g722Codec struct{}

// NewDecoder returns a G.722 decoder to 8 kHz.
func (g722Codec) NewDecoder() (Decoder, error) {
	return g722Dec{g722.NewDecoder(g722.Rate64000, g722.FlagSampleRate8000)}, nil
}

// NewEncoder returns a G.722 encoder from 8 kHz.
func (g722Codec) NewEncoder() (Encoder, error) {
	return g722Enc{g722.NewEncoder(g722.Rate64000, g722.FlagSampleRate8000)}, nil
}

// ClockScale is 1: the G.722 clock is 8000 Hz.
func (g722Codec) ClockScale() uint32 { return 1 }

// g722Dec decodes one direction. Each byte gives one 8 kHz sample.
type g722Dec struct{ d *g722.Decoder }

// Decode appends the samples of a packet.
func (d g722Dec) Decode(dst []int16, payload []byte) ([]int16, error) {
	n := len(dst)
	dst = append(dst, make([]int16, len(payload))...)
	m := d.d.Decode(dst[n:], payload)
	return dst[:n+m], nil
}

// g722Enc encodes one direction. Each 8 kHz sample gives one byte.
type g722Enc struct{ e *g722.Encoder }

// Encode appends the packet of the samples.
func (e g722Enc) Encode(dst []byte, pcm []int16) ([]byte, error) {
	n := len(dst)
	dst = append(dst, make([]byte, len(pcm))...)
	m := e.e.Encode(dst[n:], pcm)
	return dst[:n+m], nil
}

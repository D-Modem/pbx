package codec

import (
	"errors"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/gsm"
)

func init() { registry[media.CodecGSM] = gsmCodec{} }

// gsmCodec is GSM 06.10 full rate. A packet has one or more 33-byte
// frames of 20 ms.
type gsmCodec struct{}

// NewDecoder returns a GSM decoder.
func (gsmCodec) NewDecoder() (Decoder, error) { return gsmDec{gsm.NewDecoder()}, nil }

// NewEncoder returns a GSM encoder.
func (gsmCodec) NewEncoder() (Encoder, error) { return gsmEnc{gsm.NewEncoder()}, nil }

// ClockScale is 1: the GSM clock is 8000 Hz.
func (gsmCodec) ClockScale() uint32 { return 1 }

// errGSMSize tells that a packet is not a whole number of frames.
var errGSMSize = errors.New("codec: the GSM packet is not a whole number of frames")

// gsmDec decodes one direction.
type gsmDec struct{ d *gsm.Decoder }

// Decode appends the samples of each frame of a packet.
func (d gsmDec) Decode(dst []int16, payload []byte) ([]int16, error) {
	if len(payload) == 0 || len(payload)%gsm.FrameBytes != 0 {
		return dst, errGSMSize
	}
	var pcm [gsm.FrameSamples]int16
	for len(payload) > 0 {
		if err := d.d.Decode(&pcm, payload[:gsm.FrameBytes]); err != nil {
			return dst, err
		}
		dst = append(dst, pcm[:]...)
		payload = payload[gsm.FrameBytes:]
	}
	return dst, nil
}

// gsmEnc encodes one direction.
type gsmEnc struct{ e *gsm.Encoder }

// Encode appends one frame for each 160 samples. A last part shorter
// than a frame gets silence at the end.
func (e gsmEnc) Encode(dst []byte, pcm []int16) ([]byte, error) {
	var buf [gsm.FrameSamples]int16
	for len(pcm) > 0 {
		n := copy(buf[:], pcm)
		clear(buf[n:])
		dst = e.e.Encode(dst, &buf)
		pcm = pcm[n:]
	}
	return dst, nil
}

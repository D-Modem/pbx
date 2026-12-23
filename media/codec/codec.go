// Package codec converts the wideband codecs (G.722 and Opus) to G.711
// at 8 kHz and back. The apps of D-PBX work with G.711 only, so a call
// with a different codec shows its audio through Narrow.
//
// A bridge of two calls with the same wideband codec does not need
// this package: it sends the packets with no change.
package codec

import (
	"context"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// Codec makes the encoders and decoders of one codec. Each direction
// of a call needs its own, because they keep state.
type Codec interface {
	// NewDecoder returns a decoder to 8 kHz linear audio.
	NewDecoder() (Decoder, error)
	// NewEncoder returns an encoder from 8 kHz linear audio.
	NewEncoder() (Encoder, error)
	// ClockScale is the RTP clock of the codec divided by 8000.
	ClockScale() uint32
}

// Decoder decodes the packets of one direction.
type Decoder interface {
	// Decode appends the 8 kHz samples of one packet to dst.
	Decode(dst []int16, payload []byte) ([]int16, error)
}

// Encoder encodes the audio of one direction.
type Encoder interface {
	// Encode appends one packet of 8 kHz samples to dst.
	Encode(dst []byte, pcm []int16) ([]byte, error)
}

// registry holds the codecs by media codec. The init functions of this
// package fill it.
var registry = map[media.Codec]Codec{}

// Lookup returns the converter of a codec.
func Lookup(c media.Codec) (Codec, bool) {
	k, ok := registry[c]
	return k, ok
}

// Narrow returns an endpoint that shows ep in a G.711 law at 8 kHz. If
// ep is G.711, CLEARMODE, or a codec with no converter, Narrow returns
// ep. The endpoint follows a change of the codec of ep, for example
// after a re-INVITE.
//
//   - ep: the endpoint in the codec of the network.
//   - law: media.CodecPCMU or media.CodecPCMA.
func Narrow(ep media.Endpoint, law media.Codec) media.Endpoint {
	if _, ok := registry[ep.Format().Codec]; !ok {
		return ep
	}
	return &narrow{Endpoint: ep, law: law}
}

// narrow is the G.711 view of an endpoint with a wideband codec.
type narrow struct {
	media.Endpoint
	law media.Codec

	rmu   sync.Mutex // for the read direction
	dec   Decoder
	decOf media.Codec
	pcm   []int16

	wmu   sync.Mutex // for the write direction
	enc   Encoder
	encOf media.Codec
	wpcm  []int16
}

// view returns the G.711 format of a wideband format.
func (n *narrow) view(f media.Format) media.Format {
	if _, ok := registry[f.Codec]; !ok {
		return f
	}
	return media.Format{Codec: n.law, Rate: 8000, Ptime: f.Ptime}
}

// Format returns the G.711 format.
func (n *narrow) Format() media.Format { return n.view(n.Endpoint.Format()) }

// ReadFrame reads a packet and decodes it to G.711. Telephone events
// and comfort noise keep their payload.
func (n *narrow) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f, err := n.Endpoint.ReadFrame(ctx)
	if err != nil {
		return nil, err
	}
	k, ok := registry[f.Format.Codec]
	if !ok {
		return f, nil // G.711 after a re-INVITE
	}
	f.Format = n.view(f.Format)
	f.Timestamp /= k.ClockScale()
	if f.Event || f.CN {
		return f, nil
	}
	n.rmu.Lock()
	defer n.rmu.Unlock()
	if n.dec == nil || n.decOf != f.Format.Codec {
		if n.dec, err = k.NewDecoder(); err != nil {
			f.Release()
			return nil, err
		}
		n.decOf = f.Format.Codec
	}
	if n.pcm, err = n.dec.Decode(n.pcm[:0], f.Payload); err != nil || len(n.pcm) > media.MaxPayload {
		// A bad packet is one frame of silence.
		n.pcm = append(n.pcm[:0], make([]int16, f.Format.Samples())...)
	}
	f.Payload = f.Payload[:len(n.pcm)]
	g711.EncodeTo(f.Payload, n.pcm, n.law)
	return f, nil
}

// WriteFrame encodes a G.711 frame to the codec of the endpoint.
func (n *narrow) WriteFrame(ctx context.Context, f *media.Frame) error {
	want := n.Endpoint.Format()
	k, ok := registry[want.Codec]
	if !ok {
		return n.Endpoint.WriteFrame(ctx, f)
	}
	f.Timestamp *= k.ClockScale()
	if f.Event || f.CN {
		f.Format = want
		return n.Endpoint.WriteFrame(ctx, f)
	}
	n.wmu.Lock()
	var err error
	if n.enc == nil || n.encOf != want.Codec {
		if n.enc, err = k.NewEncoder(); err != nil {
			n.wmu.Unlock()
			f.Release()
			return err
		}
		n.encOf = want.Codec
	}
	n.wpcm = g711.DecodeTo(n.wpcm[:0], f.Payload, f.Format.Codec)
	out, err := n.enc.Encode(f.Payload[:0], n.wpcm)
	n.wmu.Unlock()
	if err != nil || len(out) > media.MaxPayload {
		f.Release()
		return err
	}
	f.Payload, f.Format = out, want
	return n.Endpoint.WriteFrame(ctx, f)
}

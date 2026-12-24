package g711

import (
	"context"

	"github.com/D-Modem/pbx/media"
)

// The conversion tables between the two laws (G.711 tables 1 and 2):
// the byte of the other law with the nearest linear value.
var (
	ulawToALaw [256]byte
	alawToULaw [256]byte
)

// The decode functions, not the decode tables: the init of this file
// runs before the init of g711.go.
func init() {
	for i := range 256 {
		ulawToALaw[i] = EncodeALaw(decodeULaw(byte(i)))
		alawToULaw[i] = EncodeULaw(decodeALaw(byte(i)))
	}
}

// converter is an endpoint of one law that shows the other law.
type converter struct {
	media.Endpoint
	format      media.Format // the format that the converter shows
	read, write *[256]byte   // the tables for ReadFrame and WriteFrame
}

// Convert returns an endpoint that shows ep in the format of want, for a
// voice bridge of a mu-law call and an A-law call. It converts the
// audio of each frame in place; telephone events and comfort noise
// frames pass with no change. If ep already has the codec of want, or
// one of the two codecs is not G.711, Convert returns ep.
//
// Never use Convert on a data-mode call: the conversion changes the
// bits.
//
//   - ep: the endpoint.
//   - want: the format that the other side of the bridge uses.
func Convert(ep media.Endpoint, want media.Format) media.Endpoint {
	have := ep.Format().Codec
	f := ep.Format()
	f.Codec = want.Codec
	switch {
	case have == media.CodecPCMU && want.Codec == media.CodecPCMA:
		return &converter{Endpoint: ep, format: f, read: &ulawToALaw, write: &alawToULaw}
	case have == media.CodecPCMA && want.Codec == media.CodecPCMU:
		return &converter{Endpoint: ep, format: f, read: &alawToULaw, write: &ulawToALaw}
	}
	return ep
}

// Format returns the converted format.
func (c *converter) Format() media.Format { return c.format }

// ReadFrame reads a frame and converts its audio.
func (c *converter) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f, err := c.Endpoint.ReadFrame(ctx)
	if err != nil {
		return nil, err
	}
	convert(f, c.read, c.format.Codec)
	return f, nil
}

// WriteFrame converts the audio of a frame and writes it.
func (c *converter) WriteFrame(ctx context.Context, f *media.Frame) error {
	convert(f, c.write, c.Endpoint.Format().Codec)
	return c.Endpoint.WriteFrame(ctx, f)
}

// ConvertFrame changes the audio of a G.711 frame to a codec, in
// place. A frame that has the codec, a frame that is not G.711, a
// telephone event and comfort noise do not change.
//
//   - codec: media.CodecPCMU or media.CodecPCMA.
func ConvertFrame(f *media.Frame, codec media.Codec) {
	switch {
	case f.Format.Codec == media.CodecPCMU && codec == media.CodecPCMA:
		convert(f, &ulawToALaw, codec)
	case f.Format.Codec == media.CodecPCMA && codec == media.CodecPCMU:
		convert(f, &alawToULaw, codec)
	}
}

// convert maps the audio bytes of a frame through a table.
//
//   - codec: the codec of the frame after the conversion.
func convert(f *media.Frame, table *[256]byte, codec media.Codec) {
	if f.Event || f.CN {
		return
	}
	for i, b := range f.Payload {
		f.Payload[i] = table[b]
	}
	f.Format.Codec = codec
}

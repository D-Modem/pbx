// Package media has the audio types of D-PBX: formats, frames, frame
// pools, endpoints and the relay that joins two endpoints.
package media

import (
	"fmt"
	"time"
)

// Codec is the payload encoding of a frame.
type Codec uint8

// The codecs that the core knows. Other codecs are in codec workers
// (tier 2).
const (
	CodecUnknown   Codec = iota
	CodecPCMU            // G.711 mu-law, RTP payload type 0
	CodecPCMA            // G.711 A-law, RTP payload type 8
	CodecClearmode       // RFC 4040, 64 kbit/s ISDN data with no audio
)

// String returns the SDP name of the codec.
func (c Codec) String() string {
	switch c {
	case CodecPCMU:
		return "PCMU"
	case CodecPCMA:
		return "PCMA"
	case CodecClearmode:
		return "CLEARMODE"
	}
	return fmt.Sprintf("codec(%d)", uint8(c))
}

// Format is the codec, sample rate and packet time of an endpoint.
type Format struct {
	Codec Codec
	Rate  int           // samples per second, 8000 for G.711
	Ptime time.Duration // audio in one frame, usually 20 ms
}

// G711u20 and G711a20 are the usual formats of a modem call.
var (
	G711u20 = Format{Codec: CodecPCMU, Rate: 8000, Ptime: 20 * time.Millisecond}
	G711a20 = Format{Codec: CodecPCMA, Rate: 8000, Ptime: 20 * time.Millisecond}
)

// Samples returns the number of samples in one frame.
func (f Format) Samples() int {
	return int(int64(f.Rate) * int64(f.Ptime) / int64(time.Second))
}

// Mode is the processing mode of a call's media.
type Mode uint8

// The media modes.
const (
	// ModeVoice permits transcoding, packet loss concealment, an
	// adaptive jitter buffer and echo cancellation.
	ModeVoice Mode = iota
	// ModeData is for modem, fax and ISDN data calls. It keeps the
	// payload bit-exact: no transcoding and no processing.
	ModeData
)

// String returns the name of the mode.
func (m Mode) String() string {
	if m == ModeData {
		return "data"
	}
	return "voice"
}

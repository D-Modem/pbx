// Package media has the audio types of D-PBX: formats, frames, frame
// pools, endpoints and the relay that joins two endpoints.
package media

import (
	"fmt"
	"time"
)

// Codec is the payload encoding of a frame.
type Codec uint8

// The codecs that the core knows. The apps use G.711 only; package
// media/codec converts the other codecs to G.711 and back.
const (
	CodecUnknown   Codec = iota
	CodecPCMU            // G.711 mu-law, RTP payload type 0
	CodecPCMA            // G.711 A-law, RTP payload type 8
	CodecClearmode       // RFC 4040, 64 kbit/s ISDN data with no audio
	CodecG722            // G.722 wideband, 16 kHz audio, RTP payload type 9 with an 8 kHz clock
	CodecOpus            // Opus (RFC 6716, RFC 7587), 48 kHz clock, a dynamic payload type
	CodecGSM             // GSM 06.10 full rate, 13 kbit/s, RTP payload type 3
)

// IsG711 tells if the codec is G.711 (either law).
func (c Codec) IsG711() bool { return c == CodecPCMU || c == CodecPCMA }

// String returns the SDP name of the codec.
func (c Codec) String() string {
	switch c {
	case CodecPCMU:
		return "PCMU"
	case CodecPCMA:
		return "PCMA"
	case CodecClearmode:
		return "CLEARMODE"
	case CodecG722:
		return "G722"
	case CodecOpus:
		return "opus"
	case CodecGSM:
		return "GSM"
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

// Clock returns the RTP clock rate of the format. It is the sample
// rate, but G.722 keeps the 8000 Hz clock of RFC 3551 for its 16 kHz
// audio.
func (f Format) Clock() int {
	if f.Codec == CodecG722 {
		return 8000
	}
	return f.Rate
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

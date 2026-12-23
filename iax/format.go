package iax

import (
	"time"

	"github.com/D-Modem/pbx/media"
)

// The audio formats of IAX2, as bits of IEFormat and IECapability, and
// as the subclass of voice frames (RFC 5456 section 8.7).
const (
	FormatG7231 = 1 << 0
	FormatGSM   = 1 << 1
	FormatULaw  = 1 << 2 // G.711 mu-law
	FormatALaw  = 1 << 3 // G.711 A-law
	FormatG729  = 1 << 8
	FormatG722  = 1 << 12
)

// Ptime is the audio in one voice frame of D-PBX.
const Ptime = 20 * time.Millisecond

// FormatOf returns the IAX2 format bit of a codec, and 0 if IAX2 in
// D-PBX does not support the codec.
func FormatOf(c media.Codec) uint64 {
	switch c {
	case media.CodecPCMU:
		return FormatULaw
	case media.CodecPCMA:
		return FormatALaw
	case media.CodecG722:
		return FormatG722
	case media.CodecGSM:
		return FormatGSM
	}
	return 0
}

// MediaFormat returns the media format of an IAX2 format bit, and false
// if D-PBX does not support it.
func MediaFormat(bit uint64) (media.Format, bool) {
	switch bit {
	case FormatULaw:
		return media.G711u20, true
	case FormatALaw:
		return media.G711a20, true
	case FormatG722:
		return media.Format{Codec: media.CodecG722, Rate: 16000, Ptime: Ptime}, true
	case FormatGSM:
		return media.Format{Codec: media.CodecGSM, Rate: 8000, Ptime: Ptime}, true
	}
	return media.Format{}, false
}

// Choose returns the format of a new call: the first codec of prefer
// that the caller can use. It prefers the format that the caller asks
// for, if it is in prefer. It returns 0 if there is no common format.
//
//   - want: the IEFormat of the caller.
//   - can: the IECapability of the caller.
//   - prefer: the codecs of D-PBX, in order.
func Choose(want, can uint64, prefer []media.Codec) uint64 {
	can |= want
	for _, c := range prefer {
		if b := FormatOf(c); b != 0 && b == want {
			return b
		}
	}
	for _, c := range prefer {
		if b := FormatOf(c); b != 0 && can&b != 0 {
			return b
		}
	}
	return 0
}

// Formats returns the format bits of a list of codecs.
func Formats(codecs []media.Codec) uint64 {
	var v uint64
	for _, c := range codecs {
		v |= FormatOf(c)
	}
	return v
}

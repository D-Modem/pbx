// Package g711 converts between 16-bit linear samples and G.711 mu-law
// and A-law bytes (ITU-T G.711). Apps that make sound, such as tones
// and prompts, use it. Data-mode calls never convert their payload.
package g711

import "github.com/D-Modem/pbx/media"

// The decode tables: the linear value of each byte.
var (
	ulawTable [256]int16
	alawTable [256]int16
)

func init() {
	for i := range 256 {
		ulawTable[i] = decodeULaw(byte(i))
		alawTable[i] = decodeALaw(byte(i))
	}
}

// ulawBias is the bias of mu-law encoding (G.711 table 2).
const ulawBias = 0x84

// ulawClip is the largest magnitude that mu-law encodes.
const ulawClip = 32635

// EncodeULaw returns the mu-law byte of a linear sample.
func EncodeULaw(s int16) byte {
	v := int(s)
	sign := byte(0)
	if v < 0 {
		v, sign = -v, 0x80
	}
	v = min(v, ulawClip) + ulawBias
	// The exponent is the position of the highest set bit above bit 7.
	exp := byte(7)
	for mask := 0x4000; v&mask == 0 && exp > 0; mask >>= 1 {
		exp--
	}
	mant := byte(v>>(exp+3)) & 0x0f
	return ^(sign | exp<<4 | mant)
}

// decodeULaw returns the linear value of a mu-law byte.
func decodeULaw(b byte) int16 {
	b = ^b
	exp := (b >> 4) & 0x07
	v := (int(b&0x0f)<<3 + ulawBias) << exp
	v -= ulawBias
	if b&0x80 != 0 {
		return int16(-v)
	}
	return int16(v)
}

// EncodeALaw returns the A-law byte of a linear sample.
func EncodeALaw(s int16) byte {
	v := int(s) >> 3 // A-law uses 13 bits
	sign := byte(0x80)
	if v < 0 {
		v, sign = -v-1, 0
	}
	v = min(v, 0x0fff)
	var b byte
	if v < 32 {
		b = byte(v >> 1)
	} else {
		exp := byte(1)
		for t := v >> 5; t > 1; t >>= 1 {
			exp++
		}
		b = exp<<4 | byte(v>>exp)&0x0f
	}
	return (b | sign) ^ 0x55 // even bits are inverted
}

// decodeALaw returns the linear value of an A-law byte.
func decodeALaw(b byte) int16 {
	b ^= 0x55
	exp := (b >> 4) & 0x07
	mant := int(b & 0x0f)
	var v int
	if exp == 0 {
		v = mant<<4 + 8
	} else {
		v = (mant<<4 + 0x108) << (exp - 1)
	}
	if b&0x80 == 0 {
		return int16(-v)
	}
	return int16(v)
}

// DecodeULaw returns the linear value of a mu-law byte.
func DecodeULaw(b byte) int16 { return ulawTable[b] }

// DecodeALaw returns the linear value of an A-law byte.
func DecodeALaw(b byte) int16 { return alawTable[b] }

// EncodeTo encodes linear samples to G.711 in dst, which must have the
// length of pcm.
//
//   - law: media.CodecPCMA for A-law; any other codec gives mu-law.
func EncodeTo(dst []byte, pcm []int16, law media.Codec) {
	enc := EncodeULaw
	if law == media.CodecPCMA {
		enc = EncodeALaw
	}
	for i, s := range pcm {
		dst[i] = enc(s)
	}
}

// DecodeTo appends the linear samples of a G.711 payload to dst.
//
//   - law: media.CodecPCMA for A-law; any other codec gives mu-law.
func DecodeTo(dst []int16, payload []byte, law media.Codec) []int16 {
	table := &ulawTable
	if law == media.CodecPCMA {
		table = &alawTable
	}
	for _, b := range payload {
		dst = append(dst, table[b])
	}
	return dst
}

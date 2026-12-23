// Package pdu reads and writes SMS messages in the PDU format of
// 3GPP TS 23.040, with the GSM 7-bit default alphabet and UCS-2 of
// 3GPP TS 23.038. It also reads and writes the text of USSD.
package pdu

import (
	"strings"
	"unicode/utf16"
)

// basic is the GSM 7-bit default alphabet. The index is the septet.
const basic = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞ\x1bÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?" +
	"¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"

// esc is the escape septet of the extension table.
const esc = 0x1b

// extension maps the septets after ESC to their characters.
var extension = map[byte]rune{
	0x0a: '\f', 0x14: '^', 0x28: '{', 0x29: '}', 0x2f: '\\', 0x3c: '[', 0x3d: '~',
	0x3e: ']', 0x40: '|', 0x65: '€',
}

// The tables from characters to septets. reverseExt has the septet
// after ESC.
var (
	basicRunes = []rune(basic)
	reverse    = map[rune]byte{}
	reverseExt = map[rune]byte{}
)

func init() {
	for i, r := range basicRunes {
		if i != esc {
			reverse[r] = byte(i)
		}
	}
	for s, r := range extension {
		reverseExt[r] = s
	}
}

// IsGSM7 tells if the default alphabet can encode s, with the
// extension table.
func IsGSM7(s string) bool {
	for _, r := range s {
		if _, ok := reverse[r]; ok {
			continue
		}
		if _, ok := reverseExt[r]; !ok {
			return false
		}
	}
	return true
}

// septets returns the septets of s. A character that is not in the
// alphabet gives "?".
func septets(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if v, ok := reverse[r]; ok {
			out = append(out, v)
		} else if v, ok := reverseExt[r]; ok {
			out = append(out, esc, v)
		} else {
			out = append(out, '?')
		}
	}
	return out
}

// text returns the characters of septets.
func text(sep []byte) string {
	var b strings.Builder
	for i := 0; i < len(sep); i++ {
		c := sep[i] & 0x7f
		if c == esc && i+1 < len(sep) {
			i++
			if r, ok := extension[sep[i]&0x7f]; ok {
				b.WriteRune(r)
			} else {
				b.WriteRune(' ') // an unknown extension: 23.038 says space
			}
			continue
		}
		b.WriteRune(basicRunes[c])
	}
	return b.String()
}

// pack packs septets into octets, after fill bits of padding (0 to 6)
// that align the text after a user data header.
func pack(sep []byte, fill int) []byte {
	out := make([]byte, (len(sep)*7+fill+7)/8)
	bit := fill
	for _, s := range sep {
		v := uint16(s&0x7f) << (bit % 8)
		out[bit/8] |= byte(v)
		if bit%8 > 1 {
			out[bit/8+1] |= byte(v >> 8)
		}
		bit += 7
	}
	return out
}

// unpack returns n septets of packed octets, after fill bits.
func unpack(b []byte, n, fill int) []byte {
	out := make([]byte, 0, n)
	for i := range n {
		bit := fill + i*7
		if bit/8 >= len(b) {
			break
		}
		v := uint16(b[bit/8])
		if bit/8+1 < len(b) {
			v |= uint16(b[bit/8+1]) << 8
		}
		out = append(out, byte(v>>(bit%8))&0x7f)
	}
	return out
}

// ucs2 returns s in UCS-2 (UTF-16 big-endian).
func ucs2(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, 0, 2*len(u))
	for _, v := range u {
		out = append(out, byte(v>>8), byte(v))
	}
	return out
}

// fromUCS2 returns the text of UCS-2 octets.
func fromUCS2(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return string(utf16.Decode(u))
}

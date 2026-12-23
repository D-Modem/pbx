package modem

import (
	"io"
	"math/bits"
)

// parity changes between 7-bit characters with a parity bit on the
// line of the modem and 7-bit characters with bit 7 clear on the data
// side. The async framing of the modem (start, 8 bits, stop) carries
// 7E1 and 7O1 characters with no change, because they have the same
// count of bits.
type parity struct {
	rw  io.ReadWriter // the modem
	odd bool          // odd parity; false is even
	buf []byte
}

// Read reads the characters of the caller, with the parity bit removed.
// A character with a wrong parity stays: a videotex server shows such
// errors itself.
func (p *parity) Read(b []byte) (int, error) {
	n, err := p.rw.Read(b)
	for i := range b[:n] {
		b[i] &= 0x7f
	}
	return n, err
}

// Write sends characters to the caller, with the parity bit set.
func (p *parity) Write(b []byte) (int, error) {
	p.buf = p.buf[:0]
	for _, c := range b {
		c &= 0x7f
		if (bits.OnesCount8(c)%2 == 1) != p.odd {
			c |= 0x80 // the count of ones becomes even (or odd)
		}
		p.buf = append(p.buf, c)
	}
	if _, err := p.rw.Write(p.buf); err != nil {
		return 0, err
	}
	return len(b), nil
}

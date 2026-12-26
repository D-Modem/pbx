// Package per encodes and decodes ASN.1 values with the aligned
// Packed Encoding Rules (ITU-T X.691). H.323 (H.225.0 and H.245) uses
// these rules.
//
// Marshal and Unmarshal use Go structs that have field tags. The tags
// give the ASN.1 constraints. Package documentation for the tags is in
// codec.go.
package per

import (
	"errors"
	"math/bits"
)

// ErrShort is returned when the input ends before the value.
var ErrShort = errors.New("per: short input")

// ErrRange is returned when a value is out of its constraint.
var ErrRange = errors.New("per: value out of range")

// Writer collects bits, most significant bit first.
type Writer struct {
	buf  []byte
	used uint8 // bits used in the last byte; 0 means octet aligned
}

// Bits appends the n low bits of v.
//
//   - v: the value.
//   - n: the number of bits, 0 to 64.
func (w *Writer) Bits(v uint64, n int) {
	for n > 0 {
		if w.used == 0 {
			w.buf = append(w.buf, 0)
		}
		free := int(8 - w.used)
		take := min(free, n)
		chunk := byte(v>>(n-take)) & byte(1<<take-1)
		w.buf[len(w.buf)-1] |= chunk << (free - take)
		w.used = uint8((int(w.used) + take) % 8)
		n -= take
	}
}

// Bit appends one bit.
//
//   - b: true for 1.
func (w *Writer) Bit(b bool) {
	if b {
		w.Bits(1, 1)
	} else {
		w.Bits(0, 1)
	}
}

// Align adds zero bits up to the next octet boundary.
func (w *Writer) Align() { w.used = 0 }

// Octets aligns the writer and appends b.
//
//   - b: the octets.
func (w *Writer) Octets(b []byte) {
	w.Align()
	w.buf = append(w.buf, b...)
}

// Bytes gives the encoding, padded with zero bits to whole octets.
func (w *Writer) Bytes() []byte { return w.buf }

// Reader reads bits, most significant bit first.
type Reader struct {
	b   []byte
	pos int // bit position
}

// NewReader makes a Reader for b.
//
//   - b: the encoding.
func NewReader(b []byte) *Reader { return &Reader{b: b} }

// Bits reads n bits.
//
//   - n: the number of bits, 0 to 64.
func (r *Reader) Bits(n int) (uint64, error) {
	if r.pos+n > len(r.b)*8 {
		return 0, ErrShort
	}
	var v uint64
	for n > 0 {
		off := r.pos % 8
		take := min(8-off, n)
		chunk := uint64(r.b[r.pos/8]>>(8-off-take)) & (1<<take - 1)
		v = v<<take | chunk
		r.pos += take
		n -= take
	}
	return v, nil
}

// Bit reads one bit.
func (r *Reader) Bit() (bool, error) {
	v, err := r.Bits(1)
	return v == 1, err
}

// Align skips bits up to the next octet boundary.
func (r *Reader) Align() { r.pos = (r.pos + 7) &^ 7 }

// Octets aligns the reader and reads n octets. The result shares
// memory with the input.
//
//   - n: the number of octets.
func (r *Reader) Octets(n int) ([]byte, error) {
	r.Align()
	if n < 0 || r.pos/8+n > len(r.b) {
		return nil, ErrShort
	}
	b := r.b[r.pos/8 : r.pos/8+n]
	r.pos += n * 8
	return b, nil
}

// bitLen gives the number of bits that hold v (0 for v = 0).
func bitLen(v uint64) int { return bits.Len64(v) }

// octetLen gives the number of octets that hold v (at least 1).
func octetLen(v uint64) int { return max(1, (bits.Len64(v)+7)/8) }

// putConstrained writes a constrained whole number (X.691 10.5).
//
//   - w: the writer.
//   - v: the value.
//   - lb, ub: the bounds of the value.
func putConstrained(w *Writer, v, lb, ub int64) error {
	if v < lb || v > ub {
		return ErrRange
	}
	rng := uint64(ub-lb) + 1
	off := uint64(v - lb)
	switch {
	case rng == 1:
	case rng <= 255:
		w.Bits(off, bitLen(rng-1))
	case rng == 256:
		w.Align()
		w.Bits(off, 8)
	case rng <= 65536:
		w.Align()
		w.Bits(off, 16)
	default:
		// The number of octets, as a constrained whole number, then
		// the octets.
		n := octetLen(off)
		w.Bits(uint64(n-1), bitLen(uint64(octetLen(rng-1)-1)))
		w.Align()
		w.Bits(off, n*8)
	}
	return nil
}

// getConstrained reads a constrained whole number.
//
//   - r: the reader.
//   - lb, ub: the bounds of the value.
func getConstrained(r *Reader, lb, ub int64) (int64, error) {
	rng := uint64(ub-lb) + 1
	var off uint64
	var err error
	switch {
	case rng == 1:
	case rng <= 255:
		off, err = r.Bits(bitLen(rng - 1))
	case rng == 256:
		r.Align()
		off, err = r.Bits(8)
	case rng <= 65536:
		r.Align()
		off, err = r.Bits(16)
	default:
		var n uint64
		if n, err = r.Bits(bitLen(uint64(octetLen(rng-1) - 1))); err == nil {
			r.Align()
			off, err = r.Bits(int(n+1) * 8)
		}
	}
	if err != nil {
		return 0, err
	}
	if off > uint64(ub-lb) {
		return 0, ErrRange
	}
	return lb + int64(off), nil
}

// putLength writes a length determinant (X.691 11.9).
//
//   - w: the writer.
//   - n: the length.
//   - lb, ub: the bounds; ub < 0 means no upper bound.
func putLength(w *Writer, n, lb, ub int) error {
	if ub >= 0 && ub < 65536 {
		return putConstrained(w, int64(n), int64(lb), int64(ub))
	}
	w.Align()
	switch {
	case n < 128:
		w.Bits(uint64(n), 8)
	case n < 16384:
		w.Bits(0x8000|uint64(n), 16)
	default:
		return errors.New("per: fragmented length is not supported")
	}
	return nil
}

// getLength reads a length determinant.
//
//   - r: the reader.
//   - lb, ub: the bounds; ub < 0 means no upper bound.
func getLength(r *Reader, lb, ub int) (int, error) {
	if ub >= 0 && ub < 65536 {
		v, err := getConstrained(r, int64(lb), int64(ub))
		return int(v), err
	}
	r.Align()
	v, err := r.Bits(8)
	if err != nil {
		return 0, err
	}
	switch {
	case v&0x80 == 0:
		return int(v), nil
	case v&0xc0 == 0x80:
		lo, err := r.Bits(8)
		return int(v&0x3f)<<8 | int(lo), err
	}
	return 0, errors.New("per: fragmented length is not supported")
}

// putSmall writes a normally small non-negative whole number
// (X.691 11.6).
//
//   - w: the writer.
//   - n: the number.
func putSmall(w *Writer, n int) {
	if n < 64 {
		w.Bits(uint64(n), 7)
		return
	}
	w.Bit(true)
	o := octetLen(uint64(n))
	putLength(w, o, 0, -1)
	w.Bits(uint64(n), o*8)
}

// getSmall reads a normally small non-negative whole number.
//
//   - r: the reader.
func getSmall(r *Reader) (int, error) {
	big, err := r.Bit()
	if err != nil {
		return 0, err
	}
	if !big {
		v, err := r.Bits(6)
		return int(v), err
	}
	o, err := getLength(r, 0, -1)
	if err != nil || o > 4 {
		return 0, ErrRange
	}
	v, err := r.Bits(o * 8)
	return int(v), err
}

// putUnconstrained writes an integer with no bounds (X.691 12.2.6).
//
//   - w: the writer.
//   - v: the value.
func putUnconstrained(w *Writer, v int64) {
	n := 1
	for n < 8 && (v < -(1<<(8*n-1)) || v >= 1<<(8*n-1)) {
		n++
	}
	putLength(w, n, 0, -1)
	w.Bits(uint64(v), n*8)
}

// getUnconstrained reads an integer with no bounds.
//
//   - r: the reader.
func getUnconstrained(r *Reader) (int64, error) {
	n, err := getLength(r, 0, -1)
	if err != nil {
		return 0, err
	}
	if n < 1 || n > 8 {
		return 0, ErrRange
	}
	u, err := r.Bits(n * 8)
	// Sign-extend.
	shift := 64 - n*8
	return int64(u<<shift) >> shift, err
}

// putSemi writes an integer with a lower bound only (X.691 12.2.6).
//
//   - w: the writer.
//   - v: the value.
//   - lb: the lower bound.
func putSemi(w *Writer, v, lb int64) error {
	if v < lb {
		return ErrRange
	}
	off := uint64(v - lb)
	n := octetLen(off)
	putLength(w, n, 0, -1)
	w.Bits(off, n*8)
	return nil
}

// getSemi reads an integer with a lower bound only.
//
//   - r: the reader.
//   - lb: the lower bound.
func getSemi(r *Reader, lb int64) (int64, error) {
	n, err := getLength(r, 0, -1)
	if err != nil {
		return 0, err
	}
	if n < 1 || n > 8 {
		return 0, ErrRange
	}
	u, err := r.Bits(n * 8)
	return lb + int64(u), err
}

// putOpen writes an open type: a length and the complete encoding of
// a value (X.691 11.2).
//
//   - w: the writer.
//   - b: the complete encoding of the value.
func putOpen(w *Writer, b []byte) error {
	if len(b) == 0 {
		b = []byte{0}
	}
	if err := putLength(w, len(b), 0, -1); err != nil {
		return err
	}
	w.Octets(b)
	return nil
}

// getOpen reads an open type and gives the octets of its value.
//
//   - r: the reader.
func getOpen(r *Reader) ([]byte, error) {
	n, err := getLength(r, 0, -1)
	if err != nil {
		return nil, err
	}
	return r.Octets(n)
}

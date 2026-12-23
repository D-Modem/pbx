package fax

import (
	"errors"
	"fmt"
)

// mhTable finds a code: index len<<13 | bits (codes have 2 to 13 bits).
// The value is the run length + 1; 0 is no code.
type mhTable [14 << 13]uint16

// whiteTable and blackTable are the decode tables of whiteMH and
// blackMH.
var whiteTable, blackTable = buildMH(whiteMH[:]), buildMH(blackMH[:])

// buildMH makes the decode table of a code list.
func buildMH(codes []mhCode) *mhTable {
	t := new(mhTable)
	for _, c := range codes {
		v := 0
		for _, b := range c.bits {
			v = v<<1 | int(b-'0')
		}
		t[len(c.bits)<<13|v] = uint16(c.run + 1)
	}
	return t
}

// Errors of decodeMH.
var (
	errMHCode  = errors.New("fax: a bad T.4 code")
	errMHWidth = errors.New("fax: a T.4 row is longer than the page")
)

// bitReader reads bits MSB first.
type bitReader struct {
	data []byte
	pos  int // in bits
}

// bit returns the next bit, or -1 at the end.
func (r *bitReader) bit() int {
	if r.pos >= len(r.data)*8 {
		return -1
	}
	b := int(r.data[r.pos>>3]>>(7-r.pos&7)) & 1
	r.pos++
	return b
}

// eol reads fill bits and an EOL (11 or more zeros, then a one). It
// returns false, and does not move, if no EOL is next.
func (r *bitReader) eol() bool {
	start, zeros := r.pos, 0
	for {
		switch r.bit() {
		case 0:
			zeros++
			continue
		case 1:
			if zeros >= 11 {
				return true
			}
		}
		r.pos = start
		return false
	}
}

// run reads the codes of one run: make-up codes, then a terminating
// code.
func (r *bitReader) run(t *mhTable) (int, error) {
	total := 0
	for {
		code, n := 0, 0
		for {
			b := r.bit()
			if b < 0 || n == 13 {
				return 0, errMHCode
			}
			code, n = code<<1|b, n+1
			if n >= 2 {
				if v := t[n<<13|code]; v != 0 {
					total += int(v) - 1
					if v-1 < 64 {
						return total, nil // a terminating code
					}
					break
				}
			}
		}
	}
}

// decodeMH decodes T.4 1D (modified Huffman) data with EOLs, and with
// or without fill bits before them. A row with no EOL before it also
// works. The result has one bit for each pixel (1 is white), each row
// byte-aligned.
//
//   - data: the coded data, MSB first.
//   - width, height: the size of the page; a page with fewer rows is
//     white at the end.
func decodeMH(data []byte, width, height int) ([]byte, error) {
	stride := (width + 7) / 8
	pix := make([]byte, stride*height)
	for i := range pix {
		pix[i] = 0xff
	}
	if pad := width & 7; pad != 0 { // the bits after the page are 0
		for i := stride - 1; i < len(pix); i += stride {
			pix[i] = 0xff << (8 - pad)
		}
	}
	r := &bitReader{data: data}
	for y := range height {
		eols := 0
		for r.eol() {
			eols++
		}
		if eols >= 2 || r.pos >= len(data)*8 {
			break // RTC (EOLs in a row) or the end: the page ends
		}
		row := pix[y*stride : (y+1)*stride]
		for x, black := 0, false; x < width; black = !black {
			t := whiteTable
			if black {
				t = blackTable
			}
			n, err := r.run(t)
			if err != nil {
				return nil, fmt.Errorf("%w in row %d", err, y+1)
			}
			if x+n > width {
				return nil, fmt.Errorf("%w (row %d)", errMHWidth, y+1)
			}
			if black {
				clearBits(row, x, n)
			}
			x += n
		}
	}
	return pix, nil
}

// clearBits sets n bits of row to 0 (black), from bit x.
func clearBits(row []byte, x, n int) {
	for ; n > 0 && x&7 != 0; x, n = x+1, n-1 {
		row[x>>3] &^= 0x80 >> (x & 7)
	}
	for ; n >= 8; x, n = x+8, n-8 {
		row[x>>3] = 0
	}
	for ; n > 0; x, n = x+1, n-1 {
		row[x>>3] &^= 0x80 >> (x & 7)
	}
}

// Package fax converts received fax documents. It reads the TIFF class F
// files of the D-Modem fax worker and writes them as PDF, for fax to
// email.
package fax

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Page is one page of a fax document, decoded.
type Page struct {
	Width, Height int     // in pixels
	XRes, YRes    float64 // pixels per inch
	// Comps is the number of colour components: 1 for black and white
	// or grey, 3 for RGB.
	Comps int
	// Bits is 1 for black and white, 8 for grey and colour.
	Bits int
	// Pix are the rows of the page: for Bits 1, one bit for each pixel
	// (MSB first, 1 is white), each row byte-aligned; for Bits 8, one
	// byte for each component of each pixel.
	Pix []byte
}

// Limits of a page, against a file that asks for too much memory.
const (
	maxSide  = 1 << 14 // pixels
	maxPages = 256
)

// TIFF tags that ReadTIFF uses.
const (
	tagWidth        = 256
	tagHeight       = 257
	tagBitsPerSamp  = 258
	tagCompression  = 259
	tagFillOrder    = 266
	tagStripOffsets = 273
	tagSamples      = 277
	tagStripCounts  = 279
	tagXRes         = 282
	tagYRes         = 283
	tagT4Options    = 292
	tagResUnit      = 296
)

// ErrFormat tells that a file is not a TIFF that ReadTIFF can read.
var ErrFormat = errors.New("fax: not a supported TIFF file")

// ReadTIFF reads all pages of a TIFF class F file: T.4 1D (MH)
// compression, or uncompressed grey or RGB, as the fax worker writes.
//
//   - data: the whole file.
func ReadTIFF(data []byte) ([]Page, error) {
	if len(data) < 8 {
		return nil, ErrFormat
	}
	var bo binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return nil, ErrFormat
	}
	if bo.Uint16(data[2:]) != 42 {
		return nil, ErrFormat
	}
	var pages []Page
	seen := map[uint32]bool{}
	for off := bo.Uint32(data[4:]); off != 0; {
		if seen[off] || len(pages) == maxPages {
			return nil, fmt.Errorf("%w: a loop of pages or too many pages", ErrFormat)
		}
		seen[off] = true
		tags, next, err := readIFD(data, bo, off)
		if err != nil {
			return nil, err
		}
		p, err := decodePage(data, tags)
		if err != nil {
			return nil, fmt.Errorf("fax: page %d: %w", len(pages)+1, err)
		}
		pages = append(pages, p)
		off = next
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("%w: no pages", ErrFormat)
	}
	return pages, nil
}

// field is one IFD entry: its first values as integers, and for a
// RATIONAL its value as a float.
type field struct {
	vals []uint32
	rat  float64
}

// readIFD reads the IFD at off. It returns the entries by tag and the
// offset of the next IFD.
func readIFD(data []byte, bo binary.ByteOrder, off uint32) (map[uint16]field, uint32, error) {
	if uint64(off)+2 > uint64(len(data)) {
		return nil, 0, ErrFormat
	}
	n := int(bo.Uint16(data[off:]))
	end := uint64(off) + 2 + uint64(n)*12 + 4
	if end > uint64(len(data)) {
		return nil, 0, ErrFormat
	}
	tags := make(map[uint16]field, n)
	for i := range n {
		e := data[int(off)+2+i*12:]
		tag, typ, count := bo.Uint16(e), bo.Uint16(e[2:]), bo.Uint32(e[4:])
		var size uint32
		switch typ {
		case 3: // SHORT
			size = 2
		case 4: // LONG
			size = 4
		case 5: // RATIONAL
			size = 8
		default:
			continue // a type that ReadTIFF does not use
		}
		if count == 0 || count > 1<<16 {
			continue
		}
		v := e[8:12]
		if uint64(size)*uint64(count) > 4 {
			at := bo.Uint32(e[8:])
			if uint64(at)+uint64(size)*uint64(count) > uint64(len(data)) {
				return nil, 0, ErrFormat
			}
			v = data[at : at+size*count]
		}
		var f field
		for j := range count {
			switch typ {
			case 3:
				f.vals = append(f.vals, uint32(bo.Uint16(v[j*2:])))
			case 4:
				f.vals = append(f.vals, bo.Uint32(v[j*4:]))
			case 5:
				if j == 0 && bo.Uint32(v[4:]) != 0 {
					f.rat = float64(bo.Uint32(v)) / float64(bo.Uint32(v[4:]))
				}
			}
		}
		tags[tag] = f
	}
	return tags, bo.Uint32(data[end-4:]), nil
}

// one returns the first value of a tag, or def if the tag is missing.
func one(tags map[uint16]field, tag uint16, def uint32) uint32 {
	if f, ok := tags[tag]; ok && len(f.vals) > 0 {
		return f.vals[0]
	}
	return def
}

// decodePage decodes the strips of one IFD.
func decodePage(data []byte, tags map[uint16]field) (Page, error) {
	p := Page{
		Width:  int(one(tags, tagWidth, 0)),
		Height: int(one(tags, tagHeight, 0)),
		Comps:  int(one(tags, tagSamples, 1)),
		Bits:   int(one(tags, tagBitsPerSamp, 1)),
		XRes:   tags[tagXRes].rat,
		YRes:   tags[tagYRes].rat,
	}
	if p.Width <= 0 || p.Height <= 0 || p.Width > maxSide || p.Height > maxSide {
		return p, fmt.Errorf("%w: page size %dx%d", ErrFormat, p.Width, p.Height)
	}
	if one(tags, tagResUnit, 2) == 3 { // centimetres
		p.XRes, p.YRes = p.XRes*2.54, p.YRes*2.54
	}
	if p.XRes <= 0 {
		p.XRes = 204
	}
	if p.YRes <= 0 {
		p.YRes = 196
	}
	// All strips, one after the other.
	offs, counts := tags[tagStripOffsets].vals, tags[tagStripCounts].vals
	if len(offs) == 0 || len(offs) != len(counts) {
		return p, fmt.Errorf("%w: no strips", ErrFormat)
	}
	var strips []byte
	for i, o := range offs {
		if uint64(o)+uint64(counts[i]) > uint64(len(data)) {
			return p, fmt.Errorf("%w: a strip after the end of the file", ErrFormat)
		}
		strips = append(strips, data[o:o+counts[i]]...)
	}

	switch comp := one(tags, tagCompression, 1); {
	case comp == 3 && p.Bits == 1 && p.Comps == 1:
		if one(tags, tagT4Options, 0)&1 != 0 {
			return p, fmt.Errorf("%w: 2D T.4 (MR) coding", ErrFormat)
		}
		if one(tags, tagFillOrder, 1) == 2 {
			strips = reverseBits(strips) // to MSB first
		}
		pix, err := decodeMH(strips, p.Width, p.Height)
		if err != nil {
			return p, err
		}
		p.Pix = pix
	case comp == 1 && p.Bits == 8 && (p.Comps == 1 || p.Comps == 3):
		n := p.Width * p.Height * p.Comps
		if len(strips) < n {
			return p, fmt.Errorf("%w: short strips", ErrFormat)
		}
		p.Pix = strips[:n:n]
	default:
		return p, fmt.Errorf("%w: compression %d with %d bits and %d samples", ErrFormat, comp, p.Bits, p.Comps)
	}
	return p, nil
}

// reverseBits returns data with the bits of each byte in the opposite
// order (TIFF FillOrder 2 to FillOrder 1).
func reverseBits(data []byte) []byte {
	out := make([]byte, len(data))
	for i, b := range data {
		b = b>>4 | b<<4
		b = (b&0xcc)>>2 | (b&0x33)<<2
		out[i] = (b&0xaa)>>1 | (b&0x55)<<1
	}
	return out
}

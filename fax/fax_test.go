package fax

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/png"
	"os"
	"regexp"
	"strconv"
	"testing"
)

// gopher is the T.4 1D test page: 153 x 55 pixels.
const gopherW, gopherH = 153, 55

// tiffPage is one page for makeTIFF.
type tiffPage struct {
	w, h, comp, bits, samples, fill uint32
	data                            []byte
}

// makeTIFF writes a little-endian TIFF with one IFD for each page.
func makeTIFF(pages []tiffPage) []byte {
	le := binary.LittleEndian
	b := []byte{'I', 'I', 42, 0, 0, 0, 0, 0}
	link := 4
	for _, p := range pages {
		at := len(b)
		b = append(b, p.data...)
		if len(b)&1 == 1 {
			b = append(b, 0)
		}
		res := len(b)
		b = le.AppendUint32(b, 204)
		b = le.AppendUint32(b, 1)
		b = le.AppendUint32(b, 98)
		b = le.AppendUint32(b, 1)
		ifd := len(b)
		le.PutUint32(b[link:], uint32(ifd))
		entries := [][3]uint32{ // tag, type, value
			{tagWidth, 4, p.w}, {tagHeight, 4, p.h}, {tagBitsPerSamp, 3, p.bits},
			{tagCompression, 3, p.comp}, {tagFillOrder, 3, p.fill}, {tagStripOffsets, 4, uint32(at)},
			{tagSamples, 3, p.samples}, {tagStripCounts, 4, uint32(len(p.data))},
			{tagXRes, 5, uint32(res)}, {tagYRes, 5, uint32(res + 8)}, {tagT4Options, 4, 4},
		}
		b = le.AppendUint16(b, uint16(len(entries)))
		for _, e := range entries {
			b = le.AppendUint16(b, uint16(e[0]))
			b = le.AppendUint16(b, uint16(e[1]))
			b = le.AppendUint32(b, 1)
			b = le.AppendUint32(b, e[2])
		}
		link = len(b)
		b = le.AppendUint32(b, 0)
	}
	return b
}

// withFill adds 4 fill zeros before each EOL of T.4 data, as the fax
// worker writes byte-aligned EOLs.
func withFill(in []byte) []byte {
	var w bitWriter
	zeros := 0
	for _, b := range in {
		for i := 7; i >= 0; i-- {
			if b>>i&1 == 0 {
				zeros++
				continue
			}
			if zeros >= 11 {
				zeros += 4
			}
			w.zeros(zeros)
			w.one()
			zeros = 0
		}
	}
	return w.bytes()
}

// gopherPage returns the T.4 test data and the expected 1-bit rows.
func gopherPage(t testing.TB) ([]byte, []byte) {
	t.Helper()
	g3, err := os.ReadFile("testdata/bw-gopher.ccitt_group3")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open("testdata/bw-gopher.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	stride := (gopherW + 7) / 8
	want := make([]byte, stride*gopherH)
	for y := range gopherH {
		for x := range gopherW {
			if r, _, _, _ := img.At(x, y).RGBA(); r > 0x8000 {
				want[y*stride+x/8] |= 0x80 >> (x % 8) // white is 1
			}
		}
	}
	return g3, want
}

// TestReadTIFF checks a T.4 page with fill bits, the same page in
// FillOrder 2, and a grey page.
func TestReadTIFF(t *testing.T) {
	g3, want := gopherPage(t)
	grey := bytes.Repeat([]byte{0x80}, 4*3)
	data := makeTIFF([]tiffPage{
		{w: gopherW, h: gopherH, comp: 3, bits: 1, samples: 1, fill: 1, data: withFill(g3)},
		{w: gopherW, h: gopherH, comp: 3, bits: 1, samples: 1, fill: 2, data: reverseBits(g3)},
		{w: 4, h: 3, comp: 1, bits: 8, samples: 1, fill: 1, data: grey},
	})
	pages, err := ReadTIFF(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 3 {
		t.Fatalf("%d pages", len(pages))
	}
	for i, p := range pages[:2] {
		if !bytes.Equal(p.Pix, want) {
			t.Errorf("page %d: the pixels differ", i+1)
		}
		if p.XRes != 204 || p.YRes != 98 {
			t.Errorf("page %d: resolution %v x %v", i+1, p.XRes, p.YRes)
		}
	}
	if !bytes.Equal(pages[2].Pix, grey) || pages[2].Bits != 8 {
		t.Errorf("grey page: %+v", pages[2])
	}
}

// TestReadFile checks the test file that other packages use.
func TestReadFile(t *testing.T) {
	_, want := gopherPage(t)
	data, err := os.ReadFile("testdata/gopher.tif")
	if err != nil {
		t.Fatal(err)
	}
	pages, err := ReadTIFF(data)
	if err != nil || len(pages) != 2 || !bytes.Equal(pages[0].Pix, want) || !bytes.Equal(pages[1].Pix, want) {
		t.Fatalf("%d pages, %v", len(pages), err)
	}
}

// TestReadTIFFErrors checks files that ReadTIFF must refuse.
func TestReadTIFFErrors(t *testing.T) {
	g3, _ := gopherPage(t)
	loop := makeTIFF([]tiffPage{{w: gopherW, h: gopherH, comp: 3, bits: 1, samples: 1, fill: 1, data: g3}})
	binary.LittleEndian.PutUint32(loop[len(loop)-4:], binary.LittleEndian.Uint32(loop[4:])) // the page links to itself
	for name, data := range map[string][]byte{
		"empty":    nil,
		"not TIFF": []byte("%PDF-1.4 hello"),
		"loop":     loop,
		"T.6":      makeTIFF([]tiffPage{{w: 8, h: 8, comp: 4, bits: 1, samples: 1, fill: 1, data: []byte{0}}}),
		"huge":     makeTIFF([]tiffPage{{w: 1 << 20, h: 8, comp: 1, bits: 8, samples: 1, fill: 1, data: []byte{0}}}),
		"short":    makeTIFF([]tiffPage{{w: 100, h: 100, comp: 1, bits: 8, samples: 1, fill: 1, data: []byte{0}}}),
	} {
		if _, err := ReadTIFF(data); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestWritePDF checks that each object offset in the cross-reference
// table points at its object, and the page size.
func TestWritePDF(t *testing.T) {
	g3, _ := gopherPage(t)
	pages, err := ReadTIFF(makeTIFF([]tiffPage{
		{w: gopherW, h: gopherH, comp: 3, bits: 1, samples: 1, fill: 1, data: g3},
		{w: 4, h: 3, comp: 1, bits: 8, samples: 1, fill: 1, data: make([]byte, 12)},
	}))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := WritePDF(&b, pages, "Fax from (5551234)"); err != nil {
		t.Fatal(err)
	}
	pdf := b.Bytes()
	m := regexp.MustCompile(`startxref\n(\d+)\n%%EOF\n$`).FindSubmatch(pdf)
	if m == nil {
		t.Fatal("no startxref")
	}
	xref, _ := strconv.Atoi(string(m[1]))
	entries := regexp.MustCompile(`(\d{10}) 00000 n `).FindAllSubmatch(pdf[xref:], -1)
	if len(entries) != 3+3*len(pages) {
		t.Fatalf("%d objects", len(entries))
	}
	for i, e := range entries {
		off, _ := strconv.Atoi(string(e[1]))
		if want := strconv.Itoa(i+1) + " 0 obj"; !bytes.HasPrefix(pdf[off:], []byte(want)) {
			t.Errorf("object %d is not at %d", i+1, off)
		}
	}
	for _, want := range []string{"/MediaBox [0 0 54.00 40.41]", `/Title (Fax from \(5551234\))`, "/ColorSpace /DeviceGray /BitsPerComponent 1"} {
		if !bytes.Contains(pdf, []byte(want)) {
			t.Errorf("no %q", want)
		}
	}
	if os.Getenv("FAX_PDF") != "" {
		os.WriteFile(os.Getenv("FAX_PDF"), pdf, 0o644)
	}
}

// BenchmarkFaxPage measures one A4 fine page of T.4 data (the gopher
// tiled to 1728 x 2200 rows is too complex to make here, so the test
// page stands for 1/400 of a page): ReadTIFF and WritePDF.
func BenchmarkFaxPage(b *testing.B) {
	g3, _ := gopherPage(b)
	data := makeTIFF([]tiffPage{{w: gopherW, h: gopherH, comp: 3, bits: 1, samples: 1, fill: 1, data: withFill(g3)}})
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		pages, err := ReadTIFF(data)
		if err != nil {
			b.Fatal(err)
		}
		if err := WritePDF(&bytes.Buffer{}, pages, "x"); err != nil {
			b.Fatal(err)
		}
	}
}

// bitWriter writes bits MSB first, for test data.
type bitWriter struct {
	buf  []byte
	cur  byte
	nCur uint
}

// zeros writes n zero bits.
func (w *bitWriter) zeros(n int) {
	for range n {
		w.put(0)
	}
}

// one writes a one bit.
func (w *bitWriter) one() { w.put(1) }

// put writes one bit.
func (w *bitWriter) put(bit byte) {
	w.cur = w.cur<<1 | bit
	if w.nCur++; w.nCur == 8 {
		w.buf = append(w.buf, w.cur)
		w.cur, w.nCur = 0, 0
	}
}

// bytes returns the bits, the last byte padded with zeros.
func (w *bitWriter) bytes() []byte {
	if w.nCur > 0 {
		w.buf = append(w.buf, w.cur<<(8-w.nCur))
	}
	return w.buf
}

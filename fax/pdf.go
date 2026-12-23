package fax

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// WritePDF writes pages as a PDF document: each page is one image at
// the size that its resolution gives.
//
//   - w: the destination.
//   - pages: the pages, from ReadTIFF.
//   - title: the title of the document, for example "Fax from 5551234".
func WritePDF(w io.Writer, pages []Page, title string) error {
	pw := &pdfWriter{w: bufio.NewWriter(w)}
	pw.printf("%%PDF-1.4\n%%\xe2\xe3\xcf\xd3\n")

	// Objects: 1 catalog, 2 pages, 3 info, then 3 for each page (page,
	// image, contents).
	kids := make([]byte, 0, len(pages)*8)
	for i := range pages {
		kids = append(kids, strconv.Itoa(4+i*3)+" 0 R "...)
	}
	pw.object(1, "<< /Type /Catalog /Pages 2 0 R >>")
	pw.object(2, fmt.Sprintf("<< /Type /Pages /Count %d /Kids [ %s] >>", len(pages), kids))
	pw.object(3, "<< /Title "+pdfString(title)+" /Producer (D-PBX) >>")

	var z bytes.Buffer
	zw := zlibPool.Get().(*zlib.Writer) // a zlib writer is large: keep it
	defer zlibPool.Put(zw)
	for i, p := range pages {
		page, img, content := 4+i*3, 5+i*3, 6+i*3
		wPt, hPt := float64(p.Width)*72/p.XRes, float64(p.Height)*72/p.YRes
		pw.object(page, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /XObject << /Im0 %d 0 R >> >> /Contents %d 0 R >>", wPt, hPt, img, content))

		z.Reset()
		zw.Reset(&z)
		zw.Write(p.Pix)
		zw.Close()
		space := "/DeviceGray"
		if p.Comps == 3 {
			space = "/DeviceRGB"
		}
		pw.stream(img, fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent %d /Filter /FlateDecode", p.Width, p.Height, space, p.Bits), z.Bytes())
		pw.stream(content, "", fmt.Appendf(nil, "q %.2f 0 0 %.2f 0 0 cm /Im0 Do Q\n", wPt, hPt))
	}

	// The cross-reference table and the trailer.
	xref := pw.n
	pw.printf("xref\n0 %d\n0000000000 65535 f \n", len(pw.offsets)+1)
	for _, o := range pw.offsets {
		pw.printf("%010d 00000 n \n", o)
	}
	pw.printf("trailer\n<< /Size %d /Root 1 0 R /Info 3 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(pw.offsets)+1, xref)
	if pw.err != nil {
		return pw.err
	}
	return pw.w.Flush()
}

// zlibPool keeps the zlib writers of WritePDF.
var zlibPool = sync.Pool{New: func() any {
	zw, _ := zlib.NewWriterLevel(nil, zlib.BestSpeed)
	return zw
}}

// pdfWriter writes PDF objects and keeps their offsets for the
// cross-reference table. The first error stops all writes.
type pdfWriter struct {
	w       *bufio.Writer
	n       int64   // the bytes written
	offsets []int64 // the offset of each object, from object 1
	err     error
}

// printf writes formatted text.
func (pw *pdfWriter) printf(format string, args ...any) {
	if pw.err != nil {
		return
	}
	n, err := fmt.Fprintf(pw.w, format, args...)
	pw.n += int64(n)
	pw.err = err
}

// write writes bytes.
func (pw *pdfWriter) write(b []byte) {
	if pw.err != nil {
		return
	}
	n, err := pw.w.Write(b)
	pw.n += int64(n)
	pw.err = err
}

// begin starts object id. The objects come in order of their number.
func (pw *pdfWriter) begin(id int) {
	pw.offsets = append(pw.offsets, pw.n)
	pw.printf("%d 0 obj\n", id)
}

// object writes an object with a dictionary.
func (pw *pdfWriter) object(id int, dict string) {
	pw.begin(id)
	pw.printf("%s\nendobj\n", dict)
}

// stream writes a stream object.
//
//   - dict: the entries of its dictionary, without /Length.
//   - data: the data, already encoded.
func (pw *pdfWriter) stream(id int, dict string, data []byte) {
	pw.begin(id)
	pw.printf("<< %s /Length %d >>\nstream\n", dict, len(data))
	pw.write(data)
	pw.printf("\nendstream\nendobj\n")
}

// pdfString returns s as a PDF literal string, with only printable
// ASCII.
func pdfString(s string) string {
	b := []byte{'('}
	for _, r := range s {
		switch {
		case r == '(' || r == ')' || r == '\\':
			b = append(b, '\\', byte(r))
		case r >= 0x20 && r < 0x7f:
			b = append(b, byte(r))
		default:
			b = append(b, '?')
		}
	}
	return string(append(b, ')'))
}

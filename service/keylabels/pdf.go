package keylabels

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
)

// ptPerMM is the number of PDF points in one millimetre.
const ptPerMM = 72 / 25.4

// pdfWriter makes a small PDF 1.4 file: pages with lines, rectangles and
// text in the two standard fonts. It has no compression and no
// time stamp, so the same input gives the same bytes.
type pdfWriter struct {
	pages []pdfPage
	logo  *Logo // the image of the brand; nil for none
}

// pdfPage is one page: its size in points and its content stream.
type pdfPage struct {
	w, h    float64
	content bytes.Buffer
}

// newPage adds a page and returns it.
//
//   - wMM, hMM: the page size in millimetres.
func (p *pdfWriter) newPage(wMM, hMM float64) *pdfPage {
	p.pages = append(p.pages, pdfPage{w: wMM * ptPerMM, h: hMM * ptPerMM})
	return &p.pages[len(p.pages)-1]
}

// num writes a number with at most 3 decimals and no trailing zeros.
func num(v float64) string {
	s := strconv.FormatFloat(v, 'f', 3, 64)
	for s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}
	if s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	if s == "-0" {
		s = "0"
	}
	return s
}

// op writes one content operator with its operands.
func (pg *pdfPage) op(operator string, operands ...float64) {
	for _, v := range operands {
		pg.content.WriteString(num(v))
		pg.content.WriteByte(' ')
	}
	pg.content.WriteString(operator)
	pg.content.WriteByte('\n')
}

// push saves the graphics state and sets a transform from millimetres,
// with the origin at (xMM, yMM) from the bottom left of the page.
//
//   - rotate: true turns the axes 90 degrees counterclockwise, for a
//     strip that is turned on the page.
func (pg *pdfPage) push(xMM, yMM float64, rotate bool) {
	pg.op("q")
	if rotate {
		pg.op("cm", 0, ptPerMM, -ptPerMM, 0, xMM*ptPerMM, yMM*ptPerMM)
	} else {
		pg.op("cm", ptPerMM, 0, 0, ptPerMM, xMM*ptPerMM, yMM*ptPerMM)
	}
}

// pop restores the graphics state of the last push.
func (pg *pdfPage) pop() { pg.op("Q") }

// stroke sets the line width (millimetres) and the grey level (0 black,
// 1 white) of the next lines.
func (pg *pdfPage) stroke(widthMM, grey float64) {
	pg.op("w", widthMM)
	pg.op("G", grey)
}

// line draws a line in the current units.
func (pg *pdfPage) line(x1, y1, x2, y2 float64) {
	pg.op("m", x1, y1)
	pg.op("l", x2, y2)
	pg.op("S")
}

// rect draws the outline of a rectangle in the current units.
func (pg *pdfPage) rect(x, y, w, h float64) { pg.op("re S", x, y, w, h) }

// text writes one line of text with its baseline start at (x, y).
//
//   - b: the WinAnsi bytes of the text.
//   - size: the font size in the current units.
//   - bold: true for Helvetica-Bold.
//   - c: the colour of the text.
func (pg *pdfPage) text(x, y float64, b []byte, size float64, bold bool, c RGB) {
	font := "/F1"
	if bold {
		font = "/F2"
	}
	pg.op("rg", c.R, c.G, c.B)
	fmt.Fprintf(&pg.content, "BT %s %s Tf %s %s Td (", font, num(size), num(x), num(y))
	for _, c := range b {
		if c == '(' || c == ')' || c == '\\' {
			pg.content.WriteByte('\\')
		}
		pg.content.WriteByte(c)
	}
	pg.content.WriteString(") Tj ET\n")
}

// image draws the logo in the rectangle (x, y, w, h), in the current
// units.
func (pg *pdfPage) image(x, y, w, h float64) {
	pg.op("q")
	pg.op("cm", w, 0, 0, h, x, y)
	pg.content.WriteString("/Im1 Do\n")
	pg.op("Q")
}

// writeTo writes the PDF file.
//
// Objects: 1 the catalog, 2 the page tree, 3 and 4 the fonts, 5 the
// logo if there is one, then a page object and a content object for
// each page.
func (p *pdfWriter) writeTo(w io.Writer) (int64, error) {
	var out bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")

	first, xobject := 5, ""
	if p.logo != nil {
		first, xobject = 6, " /XObject << /Im1 5 0 R >>"
	}
	var kids bytes.Buffer
	for i := range p.pages {
		fmt.Fprintf(&kids, "%d 0 R ", first+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", bytes.TrimSpace(kids.Bytes()), len(p.pages)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	if l := p.logo; l != nil {
		obj(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream",
			l.w, l.h, len(l.data), l.data))
	}
	for i := range p.pages {
		pg := &p.pages[i]
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] /Resources << /Font << /F1 3 0 R /F2 4 0 R >>%s >> /Contents %d 0 R >>",
			num(pg.w), num(pg.h), xobject, first+1+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", pg.content.Len(), pg.content.Bytes()))
	}

	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.WriteTo(w)
}

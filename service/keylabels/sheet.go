package keylabels

import (
	"fmt"
	"io"
	"strings"
)

// Key is the text of one key label: one entry for each line. The
// renderer can break a long line at spaces if the cell has more lines.
type Key struct {
	Lines []string
}

// ParseKeys reads key labels from text: one key on each line, and "|"
// between the lines of one key. An empty line is a key with no label.
// Key 1 is the first line.
//
//   - text: for example "Reception|200\n\nSales|300".
func ParseKeys(text string) []Key {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if text == "" {
		return nil
	}
	rows := strings.Split(text, "\n")
	keys := make([]Key, len(rows))
	for i, row := range rows {
		for part := range strings.SplitSeq(row, "|") {
			if part = strings.TrimSpace(part); part != "" {
				keys[i].Lines = append(keys[i].Lines, part)
			}
		}
	}
	return keys
}

// Options are the page settings of a PDF.
type Options struct {
	Paper  Paper
	Copies int     // the number of sets of strips; default 1
	Margin float64 // the page margin in mm; default 10
	Brand  *Brand  // the company brand; nil for none
}

// The layout values, in millimetres.
const (
	defaultMargin = 10.0
	maxCopies     = 100
	gap           = 4.0  // the space between two strips
	captionH      = 3.5  // the caption above each strip
	captionSize   = 2.0  // the font size of the captions
	rulerBand     = 9.0  // the band at the bottom of the page for the ruler
	rulerLength   = 100. // the length of the calibration ruler
	cutLine       = 0.2  // the width of the outline of a strip
	dividerLine   = 0.1  // the width of a line between two cells
	cellPad       = 0.8  // the space between the text and the cell sides
	lineSpacing   = 1.15 // the line height as a multiple of the font size
	minFont       = 4.0  // the smallest font size, in points
)

// The product marks. The long mark goes in the ruler band, and the short
// mark goes in the trim space next to the caption of each strip.
const (
	creditLong  = "Made with D-Modem D-PBX, d-modem.github.io/pbx"
	creditShort = "D-Modem D-PBX"
)

// drawCredit writes the first mark of marks that fits between left and
// right, aligned on the right side. It writes nothing if no mark fits.
func drawCredit(pg *pdfPage, left, right, y, size float64, marks ...string) {
	for _, m := range marks {
		b := winAnsi(m)
		if w := textWidth(b, size, false); w <= right-left {
			pg.text(right-w, y, b, size, false, grey(0.55))
			return
		}
	}
}

// placement is one strip at its position on a page.
type placement struct {
	page   int
	strip  Strip
	x, y   float64 // the bottom left of the strip on the page, in mm
	rotate bool    // the strip is turned 90 degrees
}

// Render writes a PDF with the strips of a template and the key labels.
//
//   - w: the destination of the PDF.
//   - t: the template.
//   - keys: the labels; keys[0] is key 1. Keys that the template does
//     not have are not used. A key with no label gets an empty cell.
//   - opt: the page settings.
func Render(w io.Writer, t *Template, keys []Key, opt Options) error {
	if t == nil || t.Abstract {
		return fmt.Errorf("keylabels: no template")
	}
	if opt.Copies == 0 {
		opt.Copies = 1
	}
	if opt.Copies < 0 || opt.Copies > maxCopies {
		return fmt.Errorf("keylabels: copies must be 1 to %d", maxCopies)
	}
	if opt.Margin == 0 {
		opt.Margin = defaultMargin
	}
	places, pages, err := layout(t.resolved(), opt)
	if err != nil {
		return err
	}
	var doc pdfWriter
	if opt.Brand != nil {
		doc.logo = opt.Brand.Logo
	}
	for n := range pages {
		pg := doc.newPage(opt.Paper.W, opt.Paper.H)
		drawRuler(pg, opt, t.Title(), n+1, pages)
		for _, p := range places {
			if p.page == n {
				drawPlacement(pg, p, t.Title(), keys, opt.Brand)
			}
		}
	}
	_, err = doc.writeTo(w)
	return err
}

// layout puts the strips on pages, in rows from the top left. A strip
// that does not fit on the page is turned 90 degrees.
//
// It returns the placements and the number of pages.
func layout(strips []Strip, opt Options) ([]placement, int, error) {
	left, right := opt.Margin, opt.Paper.W-opt.Margin
	top, bottom := opt.Paper.H-opt.Margin, opt.Margin+rulerBand
	if right-left < 10 || top-bottom < 10 {
		return nil, 0, fmt.Errorf("keylabels: the margin is too large for the paper")
	}
	var out []placement
	page, x, rowTop, rowH := 0, left, top, 0.0
	for range opt.Copies {
		for _, s := range strips {
			p := placement{strip: s}
			w, h := s.Width, s.Height
			switch {
			case w <= right-left && h+captionH <= top-bottom:
			case h <= right-left && w+captionH <= top-bottom:
				p.rotate, w, h = true, h, w
			default:
				return nil, 0, fmt.Errorf("keylabels: strip %q (%g x %g mm) is larger than the printable area of the paper", s.Name, s.Width, s.Height)
			}
			// The next row, then the next page, if the strip does not fit.
			if x+w > right {
				x, rowTop, rowH = left, rowTop-rowH-gap, 0
			}
			if rowTop-captionH-h < bottom {
				page, x, rowTop, rowH = page+1, left, top, 0
			}
			p.page, p.x, p.y = page, x, rowTop-captionH-h
			out = append(out, p)
			x += w + gap
			rowH = max(rowH, captionH+h)
		}
	}
	return out, page + 1, nil
}

// drawRuler writes the 100 mm calibration ruler and the page footer.
// The sysop measures the ruler to make sure that the printer did not
// scale the page.
func drawRuler(pg *pdfPage, opt Options, title string, n, pages int) {
	x, y := opt.Margin, opt.Margin+2
	pg.push(0, 0, false)
	pg.stroke(0.2, 0)
	pg.line(x, y, x+rulerLength, y)
	for mm := 0.0; mm <= rulerLength; mm += 5 {
		tick := 1.0
		if int(mm)%10 == 0 {
			tick = 2
		}
		pg.line(x+mm, y, x+mm, y+tick)
	}
	if name := opt.Brand.footerName(); name != "" {
		title = name + ", " + title
	}
	note := winAnsi(fmt.Sprintf("%s. This line must be 100 mm. Print at actual size (100 %%), not \"fit to page\". Page %d of %d.", title, n, pages))
	size := captionSize
	if room := opt.Paper.W - 2*opt.Margin; textWidth(note, size, false) > room {
		size *= room / textWidth(note, size, false)
	}
	pg.text(x, y+3, note, size, false, grey(0.3))
	// The product mark is on the ruler line, to the right of the ruler.
	drawCredit(pg, x+rulerLength+gap, opt.Paper.W-opt.Margin, y, captionSize, creditLong, creditShort)
	pg.pop()
}

// drawPlacement draws a strip, its caption and its labels.
func drawPlacement(pg *pdfPage, p placement, title string, keys []Key, brand *Brand) {
	s := p.strip
	pageH := s.Height
	if p.rotate {
		pageH = s.Width
	}
	// The caption: the strip name and its keys, not wider than the strip.
	pageW := s.Width
	if p.rotate {
		pageW = s.Height
	}
	last := s.First + s.Rows*s.Columns - 1
	caption := winAnsi(fmt.Sprintf("%s, %s, keys %d to %d", title, s.Name, s.First, last))
	size := captionSize
	if tw := textWidth(caption, size, false); tw > pageW {
		caption = winAnsi(fmt.Sprintf("%s, keys %d-%d", s.Name, s.First, last))
		size = max(captionSize*0.6, min(size, size*pageW/textWidth(caption, size, false)))
		caption = cut(caption, pageW, size, false)
	}
	pg.push(0, 0, false)
	pg.text(p.x, p.y+pageH+1, caption, size, false, grey(0.4))
	// The short product mark goes in the trim space after the caption.
	drawCredit(pg, p.x+textWidth(caption, size, false)+2, p.x+pageW, p.y+pageH+1, size, creditShort)
	pg.pop()

	if p.rotate {
		pg.push(p.x+s.Height, p.y, true)
	} else {
		pg.push(p.x, p.y, false)
	}
	drawStrip(pg, s, keys, brand)
	pg.pop()
}

// drawStrip draws one strip in its own units: millimetres from its
// bottom left corner.
func drawStrip(pg *pdfPage, s Strip, keys []Key, brand *Brand) {
	top, right, bottom, left := s.Margin[0], s.Margin[1], s.Margin[2], s.Margin[3]
	gridW, gridH := s.Width-left-right, s.Height-top-s.Header-bottom
	cellW := gridW / float64(s.Columns)
	cellH := (gridH - s.Gap*float64(s.Rows-1)) / float64(s.Rows)
	pitch := cellH + s.Gap // the distance from the top of a cell to the top of the next cell

	pg.stroke(cutLine, 0)
	pg.rect(0, 0, s.Width, s.Height)
	if s.Header > 0 {
		// The brand band, with a line under it in the brand colour.
		y := bottom + gridH
		c := grey(0.6)
		if brand != nil && (brand.Name != "" || brand.Logo != nil) {
			c = brand.Color
		}
		pg.op("w", dividerLine*2)
		pg.op("RG", c.R, c.G, c.B)
		pg.line(left, y, left+gridW, y)
		brand.drawHeader(pg, left, y, gridW, s.Header)
	}
	if s.Dividers == "lines" {
		pg.stroke(dividerLine, 0.6)
		// With no gap, one line between two rows. With a gap, a line at
		// the top and the bottom of each row, as on the vendor templates.
		for r := 1; r < s.Rows; r++ {
			y := bottom + gridH - float64(r)*pitch
			pg.line(left, y, left+gridW, y)
			if s.Gap > 0 {
				pg.line(left, y+s.Gap, left+gridW, y+s.Gap)
			}
		}
		for c := 1; c < s.Columns; c++ {
			x := left + float64(c)*cellW
			pg.line(x, bottom, x, bottom+gridH)
		}
	}

	for i := range s.Rows * s.Columns {
		n := s.First + i
		if n > len(keys) {
			break
		}
		col, row := i/s.Rows, i%s.Rows
		if s.Order == "across" {
			col, row = i%s.Columns, i/s.Columns
		}
		x := left + float64(col)*cellW
		yTop := bottom + gridH - float64(row)*pitch
		drawCell(pg, s, keys[n-1], x, yTop, cellW, cellH)
	}
}

// drawCell writes the label of one key, centred vertically in its cell.
//
//   - x, yTop: the top left corner of the cell, in mm.
//   - w, h: the size of the cell, in mm.
func drawCell(pg *pdfPage, s Strip, k Key, x, yTop, w, h float64) {
	lines := fitText(k.Lines, s.Lines, w-2*cellPad, h, s.Font, *s.BoldFirst)
	if len(lines) == 0 {
		return
	}
	size := lines[0].size / ptPerMM // the font size in mm
	blockH := size * (lineSpacing*float64(len(lines)-1) + 1)
	// The baseline of the first line. The cap height of Helvetica is
	// about 0.72 of the font size.
	baseline := yTop - (h-blockH)/2 - 0.72*size - (1-0.72)*size/2
	for _, l := range lines {
		tw := textWidth(l.text, size, l.bold)
		tx := x + cellPad
		switch s.Align {
		case "center":
			tx = x + (w-tw)/2
		case "right":
			tx = x + w - cellPad - tw
		}
		pg.text(tx, baseline, l.text, size, l.bold, black)
		baseline -= lineSpacing * size
	}
}

// textLine is one line of text that fits in a cell.
type textLine struct {
	text []byte  // WinAnsi
	size float64 // the font size in points
	bold bool
}

// fitText breaks the lines of a label into lines that fit a cell, at
// the largest font size that fits. If no size fits, it uses the
// smallest size, keeps the first lines and cuts each line with an
// ellipsis.
//
//   - in: the lines of the label.
//   - maxLines: the most lines in the cell.
//   - w, h: the text area in mm.
//   - maxPt: the largest font size in points.
//   - boldFirst: the first label line is bold.
func fitText(in []string, maxLines int, w, h, maxPt float64, boldFirst bool) []textLine {
	if len(in) == 0 {
		return nil
	}
	for size := maxPt; size >= minFont; size -= 0.25 {
		mm := size / ptPerMM
		lines := wrap(in, w, mm, boldFirst)
		if len(lines) <= maxLines && mm*(lineSpacing*float64(len(lines)-1)+1) <= h && fitsWidth(lines, w, mm) {
			return setSize(lines, size)
		}
	}
	// No size fits: the smallest size, cut to the cell.
	mm := minFont / ptPerMM
	lines := wrap(in, w, mm, boldFirst)
	fit := int((h/mm-1)/lineSpacing) + 1
	if n := max(1, min(len(lines), maxLines, fit)); n < len(lines) {
		// The lines that do not fit join the last line, so that its cut
		// shows that text is missing.
		for _, l := range lines[n:] {
			lines[n-1].text = append(append(lines[n-1].text, ' '), l.text...)
		}
		lines = lines[:n]
	}
	for i := range lines {
		lines[i].text = cut(lines[i].text, w, mm, lines[i].bold)
	}
	return setSize(lines, minFont)
}

// setSize sets the font size of each line.
func setSize(lines []textLine, size float64) []textLine {
	for i := range lines {
		lines[i].size = size
	}
	return lines
}

// fitsWidth tells if each line is not wider than w at a font size in mm.
func fitsWidth(lines []textLine, w, size float64) bool {
	for _, l := range lines {
		if textWidth(l.text, size, l.bold) > w {
			return false
		}
	}
	return true
}

// wrap breaks each label line at spaces into lines not wider than w,
// where possible. A word that is wider than w is a line by itself.
//
//   - size: the font size in mm.
func wrap(in []string, w, size float64, boldFirst bool) []textLine {
	var out []textLine
	for i, s := range in {
		bold := boldFirst && i == 0
		var cur []byte
		for _, word := range strings.Fields(s) {
			b := winAnsi(word)
			if len(cur) == 0 {
				cur = b
				continue
			}
			next := append(append(append([]byte{}, cur...), ' '), b...)
			if textWidth(next, size, bold) <= w {
				cur = next
			} else {
				out = append(out, textLine{text: cur, bold: bold})
				cur = b
			}
		}
		if len(cur) > 0 {
			out = append(out, textLine{text: cur, bold: bold})
		}
	}
	return out
}

// ellipsis is the WinAnsi code of the "..." character.
const ellipsis = 0x85

// cut returns the text, cut with an ellipsis so that it is not wider
// than w.
//
//   - size: the font size in mm.
func cut(b []byte, w, size float64, bold bool) []byte {
	if textWidth(b, size, bold) <= w {
		return b
	}
	for n := len(b) - 1; n > 0; n-- {
		c := append(append([]byte{}, b[:n]...), ellipsis)
		if textWidth(c, size, bold) <= w {
			return c
		}
	}
	return []byte{ellipsis}
}

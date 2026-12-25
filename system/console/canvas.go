// Package console is the full-screen console of a D-PBX system: a
// status screen on the local display (tty1) with the address of the web
// GUI, and a menu behind F2 for the network, the service, SSH and the
// logs. F12 shuts down or restarts the system.
package console

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"
)

// Color is one of the 8 ANSI colors. The Linux console shows only
// these, thus the console uses no other colors.
type Color uint8

// The ANSI colors.
const (
	Black Color = iota
	Red
	Green
	Yellow
	Blue
	Magenta
	Cyan
	White
)

// Style is the color and weight of a cell.
type Style struct {
	FG, BG Color
	Bold   bool
	// Bright uses the bright form of BG, for example bright yellow in
	// place of the dark yellow (orange in the D-PBX palette).
	Bright bool
}

// cell is one character position of the screen.
type cell struct {
	r rune
	s Style
}

// Canvas is a screen of W x H cells that the views draw on. Render
// writes it to a terminal.
type Canvas struct {
	W, H  int
	cells []cell
	// Linux tells that the terminal is the Linux console. It has no
	// bright backgrounds, but it shows blinking text on a bright
	// background (the framebuffer console never blinks). Other
	// terminals get the bright backgrounds of xterm (SGR 100-107).
	Linux bool
}

// NewCanvas returns a canvas of w x h spaces in white on black.
//
//   - w, h: the size of the terminal in columns and rows.
func NewCanvas(w, h int) *Canvas {
	c := &Canvas{W: w, H: h, cells: make([]cell, w*h)}
	c.Fill(0, 0, w, h, Style{FG: White, BG: Black})
	return c
}

// Fill sets a rectangle to spaces of a style. Parts outside the canvas
// are not drawn.
//
//   - x, y: the top left cell.
//   - w, h: the size in cells.
//   - s: the style of the spaces.
func (c *Canvas) Fill(x, y, w, h int, s Style) {
	for row := max(y, 0); row < min(y+h, c.H); row++ {
		for col := max(x, 0); col < min(x+w, c.W); col++ {
			c.cells[row*c.W+col] = cell{' ', s}
		}
	}
}

// Text writes a string from a cell to the right. The canvas cuts the
// text at its right edge. It returns the column after the text.
//
//   - x, y: the first cell.
//   - text: the characters, one cell each.
//   - s: the style.
func (c *Canvas) Text(x, y int, text string, s Style) int {
	for _, r := range text {
		if y >= 0 && y < c.H && x >= 0 && x < c.W {
			c.cells[y*c.W+x] = cell{r, s}
		}
		x++
	}
	return x
}

// Center writes a string in the middle of a row.
//
//   - y: the row.
//   - text: the characters.
//   - s: the style.
func (c *Canvas) Center(y int, text string, s Style) {
	c.Text((c.W-utf8.RuneCountInString(text))/2, y, text, s)
}

// Box draws a frame with lines and fills its inside.
//
//   - x, y, w, h: the frame, with the lines on its edges.
//   - s: the style of the lines and the inside.
func (c *Canvas) Box(x, y, w, h int, s Style) {
	c.Fill(x, y, w, h, s)
	for col := x + 1; col < x+w-1; col++ {
		c.Text(col, y, "─", s)
		c.Text(col, y+h-1, "─", s)
	}
	for row := y + 1; row < y+h-1; row++ {
		c.Text(x, row, "│", s)
		c.Text(x+w-1, row, "│", s)
	}
	c.Text(x, y, "┌", s)
	c.Text(x+w-1, y, "┐", s)
	c.Text(x, y+h-1, "└", s)
	c.Text(x+w-1, y+h-1, "┘", s)
}

// Row returns the characters of a row, for tests.
//
//   - y: the row.
func (c *Canvas) Row(y int) string {
	rs := make([]rune, c.W)
	for x := range rs {
		rs[x] = c.cells[y*c.W+x].r
	}
	return string(rs)
}

// Dim turns the whole canvas gray on black, the dim screen of an idle
// console on a terminal that cannot dim its palette. The text stays.
func (c *Canvas) Dim() {
	for i := range c.cells {
		c.cells[i].s = Style{FG: Black, BG: Black, Bold: true}
	}
}

// Render writes the whole canvas to a terminal with ANSI sequences: the
// cursor goes home, then each row follows. A style sequence is sent
// only where the style changes.
//
//   - w: the terminal.
func (c *Canvas) Render(w io.Writer) error {
	var b bytes.Buffer
	b.Grow(c.W * c.H * 2)
	b.WriteString("\x1b[?25l\x1b[H")
	var last Style
	first := true
	for y := 0; y < c.H; y++ {
		fmt.Fprintf(&b, "\x1b[%d;1H", y+1)
		for x := 0; x < c.W; x++ {
			cl := c.cells[y*c.W+x]
			if first || cl.s != last {
				bold := 22
				if cl.s.Bold {
					bold = 1
				}
				fmt.Fprintf(&b, "\x1b[%d;%d;", bold, 30+cl.s.FG)
				c.background(&b, cl.s, last)
				b.WriteByte('m')
				last, first = cl.s, false
			}
			b.WriteRune(cl.r)
		}
	}
	_, err := w.Write(b.Bytes())
	return err
}

// background writes the SGR parameters of the background of a style.
// On the Linux console they also turn blink on, or off after a bright
// background.
//
//   - b: the output.
//   - s: the style.
//   - last: the style before s.
func (c *Canvas) background(b *bytes.Buffer, s, last Style) {
	switch {
	case s.Bright && c.Linux:
		b.WriteString(strconv.Itoa(40 + int(s.BG)))
		b.WriteString(";5")
	case s.Bright:
		b.WriteString(strconv.Itoa(100 + int(s.BG)))
	default:
		b.WriteString(strconv.Itoa(40 + int(s.BG)))
		if last.Bright && c.Linux {
			b.WriteString(";25")
		}
	}
}

// HTML writes the canvas as an HTML page that looks as the Linux
// console does with a palette, for the screenshots of the docs. A bold
// cell uses the bright form of its color, as the Linux console does.
//
//   - w: the output.
//   - palette: the 16 colors as 0xRRGGBB, in the order of the ANSI
//     colors, then their bright forms (installer.Palette).
func (c *Canvas) HTML(w io.Writer, palette [16]uint32) error {
	var b bytes.Buffer
	fmt.Fprintf(&b, "<!DOCTYPE html><meta charset=utf-8><style>body{margin:0;background:#%06x}"+
		"pre{display:inline-block;margin:0;font:22px/24px 'Terminus','DejaVu Sans Mono',monospace;white-space:pre}"+
		"span{display:inline}</style><pre>", palette[Black])
	for y := 0; y < c.H; y++ {
		x := 0
		for x < c.W {
			s := c.cells[y*c.W+x].s
			fg := int(s.FG)
			if s.Bold {
				fg += 8
			}
			bg := int(s.BG)
			if s.Bright {
				bg += 8
			}
			fmt.Fprintf(&b, "<span style=\"color:#%06x;background:#%06x;font-weight:%s\">",
				palette[fg], palette[bg], map[bool]string{true: "bold", false: "normal"}[s.Bold])
			for ; x < c.W && c.cells[y*c.W+x].s == s; x++ {
				switch r := c.cells[y*c.W+x].r; r {
				case '<':
					b.WriteString("&lt;")
				case '>':
					b.WriteString("&gt;")
				case '&':
					b.WriteString("&amp;")
				default:
					b.WriteRune(r)
				}
			}
			b.WriteString("</span>")
		}
		b.WriteString("\n")
	}
	b.WriteString("</pre>")
	_, err := w.Write(b.Bytes())
	return err
}

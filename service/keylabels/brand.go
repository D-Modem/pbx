package keylabels

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // the logo can be a GIF file
	_ "image/jpeg"
	_ "image/png"
	"strconv"
	"strings"
)

// Brand is the company branding of the strips. A strip with a header
// band (Strip.Header) shows the logo and the name in the band. The page
// footer shows the name on each sheet.
type Brand struct {
	Name  string // the company name; "" for none
	Logo  *Logo  // nil for no logo
	Color RGB    // the colour of the name and of the line under the band
}

// RGB is a colour with each part from 0 to 1.
type RGB struct{ R, G, B float64 }

// black is the default colour of the brand.
var black = RGB{}

// grey returns a grey colour: 0 is black, 1 is white.
func grey(v float64) RGB { return RGB{v, v, v} }

// ParseColor parses a colour "#rrggbb" or "rrggbb". An empty text is
// black.
func ParseColor(s string) (RGB, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if s == "" {
		return black, nil
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if len(s) != 6 || err != nil {
		return black, fmt.Errorf("keylabels: colour %q is not #rrggbb", s)
	}
	return RGB{float64(v>>16) / 255, float64(v>>8&0xff) / 255, float64(v&0xff) / 255}, nil
}

// Logo is a decoded logo image, ready for the PDF.
type Logo struct {
	w, h int
	data []byte // the RGB samples, zlib compressed
}

// The limits of a logo.
const (
	maxLogoBytes  = 2 << 20 // the largest logo file
	maxLogoPixels = 4 << 20 // the most pixels of a decoded logo
)

// DecodeLogo reads a PNG, JPEG or GIF logo. A transparent part becomes
// white, the colour of the paper.
//
//   - b: the image file.
func DecodeLogo(b []byte) (*Logo, error) {
	if len(b) > maxLogoBytes {
		return nil, fmt.Errorf("keylabels: the logo is larger than %d MiB", maxLogoBytes>>20)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("keylabels: the logo is not a PNG, JPEG or GIF image: %w", err)
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > maxLogoPixels {
		return nil, fmt.Errorf("keylabels: the logo must have 1 to %d pixels", maxLogoPixels)
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("keylabels: the logo: %w", err)
	}
	r := img.Bounds()
	raw := make([]byte, 0, r.Dx()*r.Dy()*3)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.NRGBA64Model.Convert(img.At(x, y)).(color.NRGBA64)
			// Put the pixel on white paper.
			a := uint32(c.A)
			blend := func(v uint16) byte { return byte((uint32(v)*a + 0xffff*(0xffff-a)) / 0xffff >> 8) }
			raw = append(raw, blend(c.R), blend(c.G), blend(c.B))
		}
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return &Logo{w: r.Dx(), h: r.Dy(), data: z.Bytes()}, nil
}

// footerName returns the brand name for the page footer, or "".
func (b *Brand) footerName() string {
	if b == nil {
		return ""
	}
	return b.Name
}

// drawHeader draws the brand in the header band of a strip, in the
// units of the strip. The logo is at the left (in the centre with no
// name), and the name fills the rest of the band.
//
//   - x, y, w, h: the band, in mm from the bottom left of the strip.
func (b *Brand) drawHeader(pg *pdfPage, x, y, w, h float64) {
	if b == nil || (b.Name == "" && b.Logo == nil) || h < 2 {
		return
	}
	x, w = x+cellPad, w-2*cellPad
	y, h = y+0.5, h-1 // keep the logo and the name away from the line
	if b.Logo != nil {
		// With a name, the logo gets at most a third of the band.
		room := w
		if b.Name != "" {
			room = w / 3
		}
		lw := min(room, h*float64(b.Logo.w)/float64(b.Logo.h))
		lh := lw * float64(b.Logo.h) / float64(b.Logo.w)
		lx := x
		if b.Name == "" {
			lx = x + (w-lw)/2
		}
		pg.image(lx, y+(h-lh)/2, lw, lh)
		x, w = x+lw+1, w-lw-1
	}
	if b.Name != "" && w > 2 {
		lines := fitText([]string{b.Name}, 1, w, h, 10, true)
		if len(lines) > 0 {
			size := lines[0].size / ptPerMM
			tx := x
			if b.Logo == nil {
				tx = x + (w-textWidth(lines[0].text, size, true))/2
			}
			pg.text(tx, y+(h-0.72*size)/2, lines[0].text, size, true, b.Color)
		}
	}
}

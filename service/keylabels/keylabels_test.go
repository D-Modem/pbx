package keylabels

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// sampleKeys returns n labels with a name and a number.
func sampleKeys(n int) []Key {
	keys := make([]Key, n)
	for i := range keys {
		keys[i] = Key{Lines: []string{fmt.Sprintf("Person %d", i+1), strconv.Itoa(200 + i)}}
	}
	return keys
}

// checkPDF checks the frame of a PDF: the header, the trailer and that
// each xref offset points to its object.
func checkPDF(t *testing.T, b []byte) {
	t.Helper()
	if !bytes.HasPrefix(b, []byte("%PDF-1.4\n")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatal("no PDF header or trailer")
	}
	m := regexp.MustCompile(`startxref\n(\d+)\n`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no startxref")
	}
	xref, _ := strconv.Atoi(string(m[1]))
	if !bytes.HasPrefix(b[xref:], []byte("xref\n")) {
		t.Fatalf("startxref %d does not point to the xref table", xref)
	}
	rows := regexp.MustCompile(`(\d{10}) 00000 n `).FindAllSubmatch(b[xref:], -1)
	for i, r := range rows {
		off, _ := strconv.Atoi(string(r[1]))
		if want := fmt.Sprintf("%d 0 obj\n", i+1); !bytes.HasPrefix(b[off:], []byte(want)) {
			t.Fatalf("xref entry %d points to %q", i+1, b[off:off+10])
		}
	}
}

// TestBuiltInTemplates renders each built-in template on each named
// paper size, in portrait and landscape.
func TestBuiltInTemplates(t *testing.T) {
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Names()) < 20 {
		t.Fatalf("only %d templates", len(c.Names()))
	}
	for _, name := range c.Names() {
		tmpl := c.Template(name)
		for _, p := range Papers {
			for _, landscape := range []bool{false, true} {
				paper, _ := ParsePaper(p.Name, landscape)
				var buf bytes.Buffer
				err := Render(&buf, tmpl, sampleKeys(tmpl.Keys()), Options{Paper: paper})
				if err != nil && min(p.W, p.H) < 210 {
					continue // a long strip can be larger than a small sheet
				}
				if err != nil {
					t.Fatalf("%s on %s (landscape %v): %v", name, p.Name, landscape, err)
				}
				checkPDF(t, buf.Bytes())
			}
		}
	}
}

// TestRenderIsStable checks that the same input gives the same bytes,
// and that each label is in the PDF.
func TestRenderIsStable(t *testing.T) {
	c, _ := Load("")
	tmpl := c.Template("cisco-spa500s")
	paper, _ := ParsePaper("letter", false)
	var a, b bytes.Buffer
	keys := sampleKeys(32)
	if err := Render(&a, tmpl, keys, Options{Paper: paper, Copies: 2}); err != nil {
		t.Fatal(err)
	}
	_ = Render(&b, tmpl, keys, Options{Paper: paper, Copies: 2})
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("two renders are different")
	}
	for _, want := range []string{"(Person 1) Tj", "(231) Tj", "keys 17 to 32", "(" + creditLong + ") Tj"} {
		if !bytes.Contains(a.Bytes(), []byte(want)) {
			t.Errorf("no %q in the PDF", want)
		}
	}
}

// TestCredit checks that the short product mark goes next to the
// caption of a wide strip, and not next to the caption of a narrow one.
func TestCredit(t *testing.T) {
	c, _ := Load("")
	paper, _ := ParsePaper("letter", false)
	mark := []byte("(" + creditShort + ") Tj")
	for name, want := range map[string]bool{"hotel-faceplate": true, "cisco-spa500s": false} {
		var b bytes.Buffer
		if err := Render(&b, c.Template(name), sampleKeys(2), Options{Paper: paper}); err != nil {
			t.Fatal(err)
		}
		if got := bytes.Contains(b.Bytes(), mark); got != want {
			t.Errorf("%s: short mark %v, want %v", name, got, want)
		}
	}
}

// TestLayoutRotatesLongStrips checks that a strip longer than the page
// is turned, and that copies go to more pages.
func TestLayoutRotatesLongStrips(t *testing.T) {
	s := Strip{Name: "long", Width: 20, Height: 250}.withBuiltIn()
	a4, _ := ParsePaper("a4", true) // 297 x 210
	places, pages, err := layout([]Strip{s}, Options{Paper: a4, Margin: 10, Copies: 20})
	if err != nil {
		t.Fatal(err)
	}
	if !places[0].rotate {
		t.Error("the strip is not turned")
	}
	if pages < 2 {
		t.Errorf("20 copies on %d page", pages)
	}
	for _, p := range places {
		if p.x < 10 || p.y < 10+rulerBand || p.x+s.Height > a4.W-10+0.001 {
			t.Errorf("strip outside the printable area: %+v", p)
		}
	}
	if _, _, err := layout([]Strip{{Name: "huge", Width: 300, Height: 300}}, Options{Paper: a4, Margin: 10, Copies: 1}); err == nil {
		t.Error("a strip larger than the paper gives no error")
	}
}

// TestFitText checks the font size, the wrap and the cut of a label.
func TestFitText(t *testing.T) {
	// A short label gets the largest size.
	if l := fitText([]string{"Bob"}, 2, 20, 8, 8, false); len(l) != 1 || l[0].size != 8 {
		t.Errorf("short label: %+v", l)
	}
	// A long label goes to two lines.
	if l := fitText([]string{"Front desk reception"}, 2, 18, 8, 8, false); len(l) != 2 {
		t.Errorf("long label: %d lines", len(l))
	}
	// A label that cannot fit is cut with an ellipsis at the smallest size.
	l := fitText([]string{strings.Repeat("W", 60)}, 1, 10, 3, 8, false)
	if len(l) != 1 || l[0].size != minFont || l[0].text[len(l[0].text)-1] != ellipsis {
		t.Errorf("cut label: %+v", l)
	}
	if textWidth(l[0].text, minFont/ptPerMM, false) > 10 {
		t.Error("the cut label is wider than the cell")
	}
}

// TestParseKeys checks the text format of the labels.
func TestParseKeys(t *testing.T) {
	keys := ParseKeys("Reception | 200\r\n\nSales|300|\n")
	if len(keys) != 3 || len(keys[1].Lines) != 0 || keys[0].Lines[1] != "200" || len(keys[2].Lines) != 2 {
		t.Fatalf("%+v", keys)
	}
	if ParseKeys("\n\n") != nil {
		t.Error("empty text gives keys")
	}
}

// TestParsePaper checks the named and the custom sizes.
func TestParsePaper(t *testing.T) {
	tests := []struct {
		in        string
		landscape bool
		w, h      float64
		ok        bool
	}{
		{"A4", false, 210, 297, true},
		{"letter", true, 279.4, 215.9, true},
		{"ledger", false, 431.8, 279.4, true},
		{"100x150", false, 100, 150, true},
		{"4x6in", false, 101.6, 152.4, true},
		{"150x100mm", false, 100, 150, true},
		{"10x10", false, 0, 0, false},
		{"foolscap", false, 0, 0, false},
	}
	for _, tt := range tests {
		p, err := ParsePaper(tt.in, tt.landscape)
		if (err == nil) != tt.ok || (tt.ok && (math.Abs(p.W-tt.w) > 1e-9 || math.Abs(p.H-tt.h) > 1e-9)) {
			t.Errorf("%s: %+v, %v", tt.in, p, err)
		}
	}
}

// TestCatalogFolder checks a template folder: a new template that
// extends a built-in one, a replaced template, and errors.
func TestCatalogFolder(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("my-phone.json", `{"extends": "cisco", "models": ["X1"], "profiles": ["my-prof"], "defaults": {"font": 6},
		"strips": [{"name": "Keys", "width": 20, "height": 50, "rows": 5}]}`)
	write("snom-300.json", `{"extends": "snom", "models": ["300 new"], "strips": [{"width": 30, "height": 30, "rows": 3}]}`)
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := c.Template("my-phone")
	if m.Vendor != "Cisco" || m.Status != "untested" || m.Keys() != 5 {
		t.Errorf("my-phone: %+v", m)
	}
	if s := m.resolved()[0]; s.Font != 6 || s.Lines != 2 || !*s.BoldFirst {
		t.Errorf("my-phone defaults: %+v", s)
	}
	if c.Template("snom-300").Models[0] != "300 new" {
		t.Error("the folder did not replace snom-300")
	}
	if c.ForDevice("my-prof", "") != "my-phone" || c.ForDevice("polycom-vvx", "VVX 450") != "polycom-vvx-em-paper" || c.ForDevice("none", "") != "" {
		t.Error("ForDevice")
	}

	write("bad.json", `{"extends": "base", "models": ["B"], "strips": [{"width": 20, "height": 50, "rows": 5, "align": "middle"}]}`)
	write("loop.json", `{"extends": "loop", "models": ["L"]}`)
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "middle") || !strings.Contains(err.Error(), "loop") {
		t.Errorf("errors: %v", err)
	}
}

// BenchmarkRender measures one sheet of the largest built-in template.
func BenchmarkRender(b *testing.B) {
	c, _ := Load("")
	tmpl := c.Template("yealink-exp38")
	paper, _ := ParsePaper("a4", false)
	keys := sampleKeys(38)
	var buf bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		if err := Render(&buf, tmpl, keys, Options{Paper: paper, Copies: 4}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFitText measures the font fit of a long label, the hotspot
// of Render.
func BenchmarkFitText(b *testing.B) {
	in := []string{"Customer service team leader", "2001"}
	for b.Loop() {
		fitText(in, 2, 18, 8, 8, true)
	}
}

// TestBrand checks the colour, the logo decode and the brand band.
func TestBrand(t *testing.T) {
	if c, err := ParseColor("#ff8000"); err != nil || c != (RGB{1, 128.0 / 255, 0}) {
		t.Errorf("colour: %+v %v", c, err)
	}
	for _, bad := range []string{"red", "#12345", "#gg0000"} {
		if _, err := ParseColor(bad); err == nil {
			t.Errorf("colour %q gives no error", bad)
		}
	}
	// A transparent pixel becomes white; an opaque red pixel stays red.
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.Set(1, 0, color.NRGBA{255, 0, 0, 255})
	var b bytes.Buffer
	png.Encode(&b, img)
	logo, err := DecodeLogo(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	zr, _ := zlib.NewReader(bytes.NewReader(logo.data))
	raw, _ := io.ReadAll(zr)
	if !bytes.Equal(raw, []byte{255, 255, 255, 255, 0, 0}) || logo.w != 2 || logo.h != 1 {
		t.Errorf("logo samples %v", raw)
	}
	if _, err := DecodeLogo([]byte("GIF89a no")); err == nil {
		t.Error("a bad logo gives no error")
	}

	// The name is in the band of a strip with a header, and in the footer.
	c, _ := Load("")
	paper, _ := ParsePaper("a4", false)
	var out bytes.Buffer
	brand := &Brand{Name: "Acme Telephone", Logo: logo}
	if err := Render(&out, c.Template("aastra-m670i"), nil, Options{Paper: paper, Brand: brand}); err != nil {
		t.Fatal(err)
	}
	checkPDF(t, out.Bytes())
	if n := bytes.Count(out.Bytes(), []byte("(Acme Telephone) Tj")); n != 2 {
		t.Errorf("the name is in %d strip bands, not 2", n)
	}
	if !bytes.Contains(out.Bytes(), []byte("(Acme Telephone, Aastra / Mitel M670i.")) || !bytes.Contains(out.Bytes(), []byte("/Im1 Do")) {
		t.Error("no name in the footer, or no logo")
	}
}

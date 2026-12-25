package web

import (
	"bytes"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

// postLabels posts the key labels form, with a logo if logo is not nil.
func postLabels(t *testing.T, c *http.Client, base, csrf string, fields map[string]string, logo []byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("csrf", csrf)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	if logo != nil {
		fw, _ := mw.CreateFormFile("logo", "logo.png")
		fw.Write(logo)
	}
	mw.Close()
	res, err := c.Post(base+"/labels", mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// TestKeyLabels shows the form, makes a PDF with a brand and a logo,
// and checks the form errors.
func TestKeyLabels(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	c := client(t)
	csrf := logIn(t, c, srv.URL)

	code, _, b := get(t, c, srv.URL+"/labels?template=cisco-spa500s")
	if code != 200 || !strings.Contains(b, `value="cisco-spa500s" selected`) || !strings.Contains(b, "Custom size") || !strings.Contains(b, `href="/labels"`) {
		t.Fatalf("labels page: %d\n%s", code, b)
	}

	var logo bytes.Buffer
	png.Encode(&logo, image.NewGray(image.Rect(0, 0, 8, 4)))
	res := postLabels(t, c, srv.URL, csrf, map[string]string{"template": "cisco-spa500s", "paper": "custom", "custom": "8x12in",
		"keys": "Reception|200\n\nSales|300", "brand": "Acme", "color": "#336699", "copies": "2"}, logo.Bytes())
	pdf := body(t, res)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(pdf, "%PDF-1.4") ||
		!strings.Contains(pdf, "(Reception) Tj") || !strings.Contains(pdf, "/Subtype /Image") || !strings.Contains(pdf, "(Acme) Tj") {
		t.Fatalf("PDF: %s %s\n%.300s", res.Status, res.Header.Get("Content-Type"), pdf)
	}

	for _, tt := range []struct{ field, value, want string }{
		{"paper", "foolscap", "not a known size"},
		{"color", "blue", "#rrggbb"},
		{"template", "no-such-phone", "select a phone"},
	} {
		f := map[string]string{"template": "snom-320", "paper": "a4", "keys": "A"}
		f[tt.field] = tt.value
		res := postLabels(t, c, srv.URL, csrf, f, nil)
		if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, tt.want) {
			t.Errorf("%s=%s: %s, no %q", tt.field, tt.value, res.Status, tt.want)
		}
	}
	if res := postLabels(t, c, srv.URL, csrf, map[string]string{"template": "snom-320", "paper": "a4"}, []byte("not an image")); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad logo: %s", res.Status)
	}
}

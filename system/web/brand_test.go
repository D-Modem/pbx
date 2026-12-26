package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/service/brand"
)

// TestBranding shows the name, the colors, the logo and the log-in
// text of a site, and the footer on each page.
func TestBranding(t *testing.T) {
	logo := filepath.Join(t.TempDir(), "logo.svg")
	if err := os.WriteFile(logo, []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := brand.Config{Look: brand.Look{Name: "Acme Phones", Logo: logo, LoginText: "Staff only.", Colors: brand.Colors{Accent: "#00aa55"}}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.Brand = brand.New(cfg) })
	page := getOK(t, client(t), srv.URL+"/login")
	for _, want := range []string{"<title>Log in · Acme Phones</title>", `src="/brand/logo"`, "Staff only.", `href="/brand/style.css"`,
		`<footer class="powered-by"><a href="https://github.com/D-Modem" rel="noopener">Powered by D-Modem / D-PBX</a></footer></body>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the log-in page has no %q", want)
		}
	}
	c := client(t)
	logIn(t, c, srv.URL)
	if page := getOK(t, c, srv.URL+"/"); !strings.Contains(page, "Powered by D-Modem / D-PBX") {
		t.Error("the status page has no footer")
	}
	if css := getOK(t, c, srv.URL+"/brand/style.css"); !strings.Contains(css, "--accent: #00aa55;") {
		t.Errorf("css %q", css)
	}
	res, err := http.Get(srv.URL + "/brand/logo")
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if res.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("logo headers %v", res.Header)
	}
	if res, _ := http.Get(srv.URL + "/brand/favicon"); res.StatusCode != http.StatusNotFound {
		t.Errorf("favicon %d", res.StatusCode)
	}
}

// TestFooterWithNoBrand: the standard look has the footer too.
func TestFooterWithNoBrand(t *testing.T) {
	srv, _, _, _ := testGUIWith(t, nil)
	if page := getOK(t, client(t), srv.URL+"/login"); !strings.Contains(page, "Powered by D-Modem / D-PBX") || !strings.Contains(page, "· D-PBX</title>") {
		t.Errorf("%s", page)
	}
}

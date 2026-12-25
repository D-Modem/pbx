package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// post sends a form with the CSRF token and returns the status, the
// redirect target and the body.
func post(t *testing.T, c *http.Client, u, csrf string, v url.Values) (int, string, string) {
	t.Helper()
	if v == nil {
		v = url.Values{}
	}
	v.Set("csrf", csrf)
	res, err := c.PostForm(u, v)
	if err != nil {
		t.Fatal(err)
	}
	b := body(t, res)
	return res.StatusCode, res.Header.Get("Location"), b
}

// get returns the status, the content type and the body of a page.
func get(t *testing.T, c *http.Client, u string) (int, string, string) {
	t.Helper()
	res, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	b := body(t, res)
	return res.StatusCode, res.Header.Get("Content-Type"), b
}

// TestDevices adopts an unknown DP752, makes its extensions, sets a
// line, and checks the files, the token and the resync.
func TestDevices(t *testing.T) {
	srv, s, tenant, reloads := testGUI(t)
	ctx := context.Background()
	c := client(t)
	csrf := logIn(t, c, srv.URL)

	// An unknown device asked for a file.
	if err := s.NotePending(ctx, store.PendingDevice{MAC: "000b82123456", Profile: "grandstream-dp75x", IP: "10.0.0.50", File: "cfg000b82123456.xml"}); err != nil {
		t.Fatal(err)
	}
	if code, _, b := get(t, c, srv.URL+"/devices"); code != 200 || !strings.Contains(b, "000b82123456") || !strings.Contains(b, "Adopt") || !strings.Contains(b, `href="/devices"`) {
		t.Fatalf("devices page: %d\n%s", code, b)
	}
	if code, _, b := get(t, c, srv.URL+"/devices/new?mac=000b82123456&profile=grandstream-dp75x"); code != 200 || !strings.Contains(b, `value="000b82123456"`) {
		t.Fatalf("adopt form: %d\n%s", code, b)
	}

	// A wrong MAC address is refused.
	if code, _, b := post(t, c, srv.URL+"/devices", csrf, url.Values{"mac": {"xyz"}, "profile": {"grandstream-dp75x"}}); code != http.StatusBadRequest || !strings.Contains(b, "12 hex digits") {
		t.Errorf("wrong MAC: %d", code)
	}
	code, loc, _ := post(t, c, srv.URL+"/devices", csrf, url.Values{"mac": {"00:0B:82:12:34:56"}, "profile": {"grandstream-dp75x"}, "name": {"DECT"}, "enabled": {"on"}})
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/devices/") {
		t.Fatalf("add: %d %q", code, loc)
	}
	base := srv.URL + strings.TrimSuffix(loc, "?done=saved")
	id, _ := strconv.ParseInt(strings.TrimPrefix(strings.TrimSuffix(loc, "?done=saved"), "/devices/"), 10, 64)
	dev, err := s.GetDevice(ctx, tenant, id)
	if err != nil || dev.MAC != "000b82123456" || len(dev.AdminSecret) < 26 || len(dev.Token) < 26 {
		t.Fatalf("added device: %+v %v", dev, err)
	}
	if p, _ := s.ListPending(ctx); len(p) != 0 {
		t.Error("the adopted device is still unknown")
	}

	// Five handsets get extensions 401 to 405.
	if code, loc, _ := post(t, c, base+"/extensions", csrf, url.Values{"first": {"401"}}); code != http.StatusSeeOther || !strings.Contains(loc, "done=extensions") {
		t.Fatalf("make extensions: %d %q", code, loc)
	}
	lines, _ := s.DeviceLines(ctx, id)
	if len(lines) != 5 || lines[4].Extension.Number != "405" || lines[0].Extension.Name != "DECT handset 1" || *reloads != 1 {
		t.Fatalf("lines %+v, reloads %d", lines, *reloads)
	}

	// Save: line 1 gets an IPEI, a profile setting and a raw setting.
	// The empty admin password keeps the old one.
	form := url.Values{"mac": {dev.MAC}, "profile": {dev.Profile}, "name": {"Front desk"}, "enabled": {"on"},
		"port.1": {strconv.FormatInt(lines[0].Extension.ID, 10)}, "port.1.ipei": {"0123456789"},
		"port.2": {strconv.FormatInt(lines[1].Extension.ID, 10)}, "extra": {"raw.P1234=7\n\n"}}
	if code, loc, b := post(t, c, base, csrf, form); code != http.StatusSeeOther {
		t.Fatalf("save: %d %q\n%s", code, loc, b)
	}
	saved, _ := s.GetDevice(ctx, tenant, id)
	lines, _ = s.DeviceLines(ctx, id)
	if saved.Name != "Front desk" || saved.AdminSecret != dev.AdminSecret || saved.Settings["raw.P1234"] != "7" || len(lines) != 2 || lines[0].Settings["ipei"] != "0123456789" {
		t.Fatalf("saved %+v, lines %+v", saved, lines)
	}
	// Two lines with one extension are refused.
	form.Set("port.2", form.Get("port.1"))
	if code, _, b := post(t, c, base, csrf, form); code != http.StatusBadRequest || !strings.Contains(b, "same extension") {
		t.Errorf("same extension twice: %d", code)
	}

	// The device page has the URL, the files and the masked password.
	code, _, b := get(t, c, base)
	if code != 200 || !strings.Contains(b, "Provisioning URL") || !strings.Contains(b, "cfg000b82123456.xml") || !strings.Contains(b, "ipei_0123456789.xml") || strings.Contains(b, saved.AdminSecret) {
		t.Fatalf("device page: %d\n%s", code, b)
	}
	// The key labels page gets the labels of the lines and of the
	// "label.N" settings.
	if !strings.Contains(b, "/labels?device=") {
		t.Error("the device page has no link to the key labels")
	}
	form.Set("port.2", strconv.FormatInt(lines[1].Extension.ID, 10))
	form.Set("extra", "label.4=Lobby|100")
	if code, _, _ := post(t, c, base, csrf, form); code != http.StatusSeeOther {
		t.Fatalf("save label.4: %d", code)
	}
	if code, _, b := get(t, c, srv.URL+"/labels?device="+itoa(id)); code != 200 || !strings.Contains(b, "DECT handset 1|401\nDECT handset 2|402\n\nLobby|100\n") {
		t.Errorf("labels of the device: %d\n%s", code, b)
	}
	if _, _, b := get(t, c, base+"?reveal=1"); !strings.Contains(b, saved.AdminSecret) {
		t.Error("reveal does not show the admin password")
	}
	code, ctype, b := get(t, c, base+"/files/0")
	if code != 200 || !strings.HasPrefix(ctype, "text/plain") || strings.Contains(b, lines[0].Extension.SIPSecret) {
		t.Fatalf("file: %d %s\n%s", code, ctype, b)
	}
	if _, _, b := get(t, c, base+"/files/0?reveal=1"); !strings.Contains(b, lines[0].Extension.SIPSecret) {
		t.Error("reveal does not show the SIP password")
	}
	if code, _, _ := get(t, c, base+"/files/99"); code != http.StatusNotFound {
		t.Errorf("file 99: %d", code)
	}

	// A new token.
	if code, loc, _ := post(t, c, base+"/token", csrf, nil); code != http.StatusSeeOther || !strings.Contains(loc, "done=token") {
		t.Fatalf("token: %d %q", code, loc)
	}
	if d, _ := s.GetDevice(ctx, tenant, id); d.Token == saved.Token {
		t.Error("the token did not change")
	}
	// The sip-notify resync is not ready in this test; the page shows
	// the error.
	if code, loc, _ := post(t, c, base+"/resync", csrf, nil); code != http.StatusSeeOther || !strings.Contains(loc, "error=") {
		t.Errorf("resync: %d %q", code, loc)
	}

	if code, _, _ := post(t, c, base+"/delete", csrf, nil); code != http.StatusSeeOther {
		t.Fatalf("delete: %d", code)
	}
	if _, err := s.GetDevice(ctx, tenant, id); err == nil {
		t.Error("the device is not deleted")
	}
	if code, _, _ := get(t, c, base); code != http.StatusNotFound {
		t.Errorf("deleted device page: %d", code)
	}
}

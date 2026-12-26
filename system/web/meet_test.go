package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// fakeMeet is the SIP channel for the meeting page.
type fakeMeet struct{ user string }

func (f *fakeMeet) MeetPass(user string) string {
	f.user = user
	return "one-time"
}

// TestMeet checks the meeting page: the link from the portal, the
// settings of the script, the security header, and the one-time
// password.
func TestMeet(t *testing.T) {
	meet := &fakeMeet{}
	srv, st, tenant, _ := testGUIConfig(t, func(d *Deps) { d.Meet = meet }, func(c *Config) {
		c.Meet = MeetConfig{WebSocket: "wss://pbx.example.com:8089", TURN: []ICEServer{{URLs: []string{"turn:turn.example.com"}, Username: "u", Credential: "c"}}}
	})
	if _, err := st.AddExtension(context.Background(), tenant, store.Extension{Number: "201", SIPUser: "ann", SIPSecret: "x", PIN: "4711", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	_, _, csrf := phoneLogIn(t, c, srv.URL, "201", "4711")
	if page := getOK(t, c, srv.URL+"/phone"); !strings.Contains(page, `action="/phone/meet"`) {
		t.Fatal("the portal has no meeting form")
	}
	res, err := c.Get(srv.URL + "/phone/meet?room=800")
	if err != nil || res.Header.Get("Location") != "/phone/meet/800" {
		t.Fatalf("the form goes to %q (%v)", res.Header.Get("Location"), err)
	}
	res.Body.Close()

	res, err = c.Get(srv.URL + "/phone/meet/800")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{`data-room="800"`, `data-ws="wss://pbx.example.com:8089"`, `data-domain="pbx.example.com"`, `turn:turn.example.com`, `/static/meet.js`, `data-csrf="` + csrf + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %q", want)
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self' wss://pbx.example.com:8089;") {
		t.Errorf("CSP %q", csp)
	}

	// The password: only with the CSRF token of the session.
	res, err = c.PostForm(srv.URL+"/phone/meet/800/pass", url.Values{"csrf": {"bad"}})
	if err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("pass with a bad token: %v %v", res.StatusCode, err)
	}
	res.Body.Close()
	res, err = c.PostForm(srv.URL+"/phone/meet/800/pass", url.Values{"csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil || got["user"] != "201" || got["password"] != "one-time" || meet.user != "ann" {
		t.Fatalf("pass %v %v, for SIP user %q", got, err, meet.user)
	}
	res.Body.Close()

	// A room that a SIP URI cannot hold.
	if res, _ := c.Get(srv.URL + "/phone/meet/a%3Cb"); res.StatusCode != http.StatusNotFound {
		t.Errorf("a bad room: %d", res.StatusCode)
	}
	if res, _ := c.Get(srv.URL + "/static/meet.js"); res.StatusCode != http.StatusOK {
		t.Errorf("meet.js: %d", res.StatusCode)
	}
}

// TestMeetOff checks that there is no meeting page without the
// websocket setting.
func TestMeetOff(t *testing.T) {
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.Meet = &fakeMeet{} })
	if _, err := st.AddExtension(context.Background(), tenant, store.Extension{Number: "201", SIPUser: "201", SIPSecret: "x", PIN: "4711", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	phoneLogIn(t, c, srv.URL, "201", "4711")
	if page := getOK(t, c, srv.URL+"/phone"); strings.Contains(page, "/phone/meet") {
		t.Error("the portal has a meeting form")
	}
	if res, _ := c.Get(srv.URL + "/phone/meet/800"); res.StatusCode != http.StatusNotFound {
		t.Errorf("the meeting page: %d", res.StatusCode)
	}
}

// TestBrowserPhone checks the browser phone: the link from the portal,
// the number of a link, the scripts, the security header, and the
// one-time password.
func TestBrowserPhone(t *testing.T) {
	meet := &fakeMeet{}
	srv, st, tenant, _ := testGUIConfig(t, func(d *Deps) { d.Meet = meet }, func(c *Config) {
		c.Meet = MeetConfig{WebSocket: "wss://pbx.example.com:8089"}
	})
	if _, err := st.AddExtension(context.Background(), tenant, store.Extension{Number: "201", SIPUser: "ann", SIPSecret: "x", PIN: "4711", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	_, _, csrf := phoneLogIn(t, c, srv.URL, "201", "4711")
	if page := getOK(t, c, srv.URL+"/phone"); !strings.Contains(page, `href="/phone/call"`) {
		t.Fatal("the portal has no link to the browser phone")
	}
	res, err := c.Get(srv.URL + "/phone/call?number=%2B1%20555-0100")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{`value="&#43;15550100"`, `data-ws="wss://pbx.example.com:8089"`, `/static/sip.js`, `/static/call.js`, `id="rtt-out"`, `data-csrf="` + csrf + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %q", want)
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self' wss://pbx.example.com:8089;") {
		t.Errorf("CSP %q", csp)
	}
	if page := getOK(t, c, srv.URL+"/phone/call?number=<x>"); strings.Contains(page, "&lt;x&gt;") {
		t.Error("a bad number is in the page")
	}
	res, err = c.PostForm(srv.URL+"/phone/call/pass", url.Values{"csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil || got["user"] != "201" || got["password"] != "one-time" || meet.user != "ann" {
		t.Fatalf("pass %v %v", got, err)
	}
	res.Body.Close()
	for _, js := range []string{"sip.js", "call.js", "meet.js"} {
		if res, _ := c.Get(srv.URL + "/static/" + js); res.StatusCode != http.StatusOK {
			t.Errorf("%s: %d", js, res.StatusCode)
		}
	}
}

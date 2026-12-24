package web

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// boardFeatures is a module.Features where only user 203 has do not
// disturb.
type boardFeatures struct{}

// UserFeatures returns DND for 203.
func (boardFeatures) UserFeatures(_ context.Context, user string) (module.UserFeatures, error) {
	return module.UserFeatures{DND: user == "203"}, nil
}

// SetUserFeatures does nothing.
func (boardFeatures) SetUserFeatures(context.Context, string, module.UserFeatures) error { return nil }

// TestSwitchboard shows the lamps of four extensions, moves a call and
// ends it.
func TestSwitchboard(t *testing.T) {
	var moved []string
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) {
		d.Features = boardFeatures{}
		d.InCall = func(user string) bool { return user == "dev202" }
		d.Registered = func(user string) (Registration, bool) { return Registration{}, user != "dev204" }
		d.Redirect = func(id, exten string) bool {
			moved = append(moved, id+" "+exten)
			return id == "abc@pbx"
		}
	})
	for _, n := range []string{"201", "202", "203", "204"} {
		if _, err := st.AddExtension(context.Background(), tenant, store.Extension{Number: n, Name: "User " + n, SIPUser: "dev" + n, SIPSecret: "x", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	res, err := c.Get(srv.URL + "/switchboard")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{
		`class="lamp idle" data-exten="201"`, `class="lamp busy" data-exten="202"`,
		`class="lamp dnd" data-exten="203"`, `class="lamp offline" data-exten="204"`,
		`draggable="true" data-id="abc@pbx"`, `/static/switchboard.js`, `id="drop"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the switchboard has no %q", want)
		}
	}
	for _, tc := range []struct{ path, id, exten, done string }{
		{"/switchboard/move", "abc@pbx", "202", "moved"},
		{"/switchboard/move", "nope", "202", "gone"},
		{"/switchboard/move", "abc@pbx", " ", "gone"}, // no number
		{"/switchboard/end", "abc@pbx", "", "ended"},
	} {
		res, err := c.PostForm(srv.URL+tc.path, url.Values{"csrf": {csrf}, "id": {tc.id}, "exten": {tc.exten}})
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		if loc := res.Header.Get("Location"); loc != "/switchboard?done="+tc.done {
			t.Errorf("%s %s %q: redirect to %q, want done=%s", tc.path, tc.id, tc.exten, loc, tc.done)
		}
	}
	if strings.Join(moved, "|") != "abc@pbx 202|nope 202" {
		t.Errorf("moves %q", moved)
	}
	// The script is a static file: the page has no inline script.
	res, err = c.Get(srv.URL + "/static/switchboard.js")
	if err != nil {
		t.Fatal(err)
	}
	if js := body(t, res); res.StatusCode != 200 || !strings.Contains(js, "dragstart") {
		t.Errorf("switchboard.js: %d", res.StatusCode)
	}
}

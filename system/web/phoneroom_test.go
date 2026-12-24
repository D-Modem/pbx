package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// TestPhoneRooms checks the rooms of the user portal: the owner sees
// the room, sets the PIN, locks it, and mutes and removes a caller.
// Another user sees no room and gets 404.
func TestPhoneRooms(t *testing.T) {
	live := &fakeLive{}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.Conferences = live })
	ctx := context.Background()
	for _, e := range []store.Extension{
		{Number: "201", SIPUser: "201", SIPSecret: "x", PIN: "4711", Enabled: true},
		{Number: "202", SIPUser: "202", SIPSecret: "x", PIN: "4712", Enabled: true},
	} {
		if _, err := st.AddExtension(ctx, tenant, e); err != nil {
			t.Fatal(err)
		}
	}

	other := client(t)
	_, _, csrf2 := phoneLogIn(t, other, srv.URL, "202", "4712")
	if page := getOK(t, other, srv.URL+"/phone"); strings.Contains(page, "Conference room") {
		t.Fatalf("202 sees the room of 201:\n%s", page)
	}
	res, err := other.PostForm(srv.URL+"/phone/rooms/ops/7", url.Values{"csrf": {csrf2}, "do": {"kick"}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusNotFound || live.kicked {
		t.Fatalf("202 removed a caller of 201: %s", res.Status)
	}

	c := client(t)
	_, _, csrf := phoneLogIn(t, c, srv.URL, "201", "4711")
	if page := getOK(t, c, srv.URL+"/phone"); !strings.Contains(page, "Conference room ops") || !strings.Contains(page, "Ann &lt;201&gt;") {
		t.Fatalf("room of 201:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/phone/rooms/ops/pin", csrf, url.Values{"pin": {" 2468 "}}); loc != "/phone?done=pin" || live.pin != "2468" {
		t.Errorf("PIN: %s %q", loc, live.pin)
	}
	if loc := postForm(t, c, srv.URL+"/phone/rooms/ops/pin", csrf, url.Values{"pin": {"12ab"}}); !strings.Contains(loc, "error=") {
		t.Errorf("bad PIN: %s", loc)
	}
	if loc := postForm(t, c, srv.URL+"/phone/rooms/ops/lock", csrf, url.Values{"lock": {"1"}}); loc != "/phone?done=locked" || !live.locked {
		t.Errorf("lock: %s", loc)
	}
	if page := getOK(t, c, srv.URL+"/phone?done=locked"); !strings.Contains(page, "The room is locked") || !strings.Contains(page, "Open the room") {
		t.Errorf("after lock:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/phone/rooms/ops/7", csrf, url.Values{"do": {"mute"}}); loc != "/phone?done=muted" || !live.muted {
		t.Errorf("mute: %s", loc)
	}
	if loc := postForm(t, c, srv.URL+"/phone/rooms/ops/7", csrf, url.Values{"do": {"kick"}}); loc != "/phone?done=kicked" || !live.kicked {
		t.Errorf("kick: %s", loc)
	}
}

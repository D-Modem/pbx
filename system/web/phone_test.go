package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/features"
	"github.com/D-Modem/pbx/system/store"
)

// phoneLogIn logs in to the user portal and returns the status, the
// Location and the CSRF token of the portal page.
func phoneLogIn(t *testing.T, c *http.Client, base, user, pin string) (int, string, string) {
	t.Helper()
	res, err := c.PostForm(base+"/phone/login", url.Values{"user": {user}, "pin": {pin}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if res.StatusCode != http.StatusSeeOther {
		return res.StatusCode, "", ""
	}
	m := csrfRE.FindStringSubmatch(getOK(t, c, base+"/phone"))
	if m == nil {
		t.Fatal("no CSRF token on the portal page")
	}
	return res.StatusCode, res.Header.Get("Location"), m[1]
}

// TestUserPortal logs in with an extension and its PIN, changes the
// forwards, and uses the own voicemail and recordings only.
func TestUserPortal(t *testing.T) {
	dir := t.TempDir()
	mine, other := filepath.Join(dir, "mine.wav"), filepath.Join(dir, "other.wav")
	os.WriteFile(mine, []byte("mine"), 0o644)
	os.WriteFile(other, []byte("other"), 0o644)
	feats := new(features.Memory)
	vm := &fakeBoxes{msgs: map[string][]module.VoicemailMessage{
		"201": {{ID: "m1", From: "+15550001111", Time: time.Now(), Duration: 3 * time.Second, New: true}},
		"202": {{ID: "m1", From: "secret", Time: time.Now(), New: true}},
	}}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) {
		d.History, d.RecordDir, d.Voicemail, d.Features = true, dir, vm, feats
	})
	ctx := context.Background()
	for _, e := range []store.Extension{
		{Number: "201", Name: "Ann", SIPUser: "201", SIPSecret: "x", PIN: "4711", Enabled: true},
		{Number: "202", SIPUser: "202", SIPSecret: "x", Enabled: true},
		{Number: "203", SIPUser: "203", SIPSecret: "x", PIN: "4711", Enabled: false},
	} {
		if _, err := st.AddExtension(ctx, tenant, e); err != nil {
			t.Fatal(err)
		}
	}
	cols := []string{"tenant_id", "call_id", "started", "src", "dst", "peer", "disposition", "cause", "mode", "bytes_in", "bytes_out", "recording"}
	ids := map[string]int64{}
	for _, r := range [][]any{{"c1", "15550001111", "201", "sip:201", mine}, {"c2", "300", "400", "sip:400", other}} {
		id, err := st.Insert(ctx, "pbx_cdr", cols, tenant, r[0], time.Now().UTC(), r[1], r[2], r[3], "answered", 16, "voice", 0, 0, r[4])
		if err != nil {
			t.Fatal(err)
		}
		ids[r[0].(string)] = id
	}

	c := client(t)
	for _, bad := range [][2]string{{"201", "0000"}, {"202", ""}, {"203", "4711"}, {"999", "4711"}} {
		if code, _, _ := phoneLogIn(t, c, srv.URL, bad[0], bad[1]); code != http.StatusUnauthorized {
			t.Errorf("log-in %s/%s: %d, want 401", bad[0], bad[1], code)
		}
	}
	code, loc, csrf := phoneLogIn(t, c, srv.URL, " 201 ", "4711")
	if code != http.StatusSeeOther || loc != "/phone" {
		t.Fatalf("log-in: %d %s", code, loc)
	}
	page := getOK(t, c, srv.URL+"/phone")
	if !strings.Contains(page, "Ann (201)") || !strings.Contains(page, `action="/phone/logout"`) || !strings.Contains(page, "&#43;15550001111") ||
		!strings.Contains(page, "/phone/calls/"+itoa(ids["c1"])+"/recording") || strings.Contains(page, ">300<") || strings.Contains(page, "secret") {
		t.Fatalf("portal page:\n%s", page)
	}

	// The settings.
	// A setting that the form does not show, for example the speed
	// dial, stays.
	keep := module.UserFeatures{Blocked: []string{"+15550100"}}
	keep.SpeedDial[2] = "5550199"
	feats.SetUserFeatures(ctx, "201", keep)
	form := url.Values{"dnd": {"1"}, "forward_busy": {" *97 "}, "forward_noanswer": {"+15559870000"},
		"call_waiting": {"1"}, "reject_anonymous": {"1"}}
	if loc := postForm(t, c, srv.URL+"/phone/features", csrf, form); loc != "/phone?done=saved" {
		t.Errorf("save: %s", loc)
	}
	f, _ := feats.UserFeatures(ctx, "201")
	want := module.UserFeatures{DND: true, ForwardBusy: "*97", ForwardNoAnswer: "+15559870000",
		RejectAnonymous: true, FollowMeOff: true, SpeedDial: keep.SpeedDial, Blocked: keep.Blocked}
	if !f.Equal(want) {
		t.Errorf("features %+v, want %+v", f, want)
	}
	if loc := postForm(t, c, srv.URL+"/phone/features", csrf, url.Values{"forward_all": {"sip:evil@example.com"}}); !strings.Contains(loc, "error=") {
		t.Errorf("a forward that is not a number: %s", loc)
	}
	if f2, _ := feats.UserFeatures(ctx, "201"); !f2.Equal(f) {
		t.Errorf("a refused form changed the features: %+v", f2)
	}

	// The own voicemail and recording only.
	res, _ := c.Get(srv.URL + "/phone/voicemail/m1/audio")
	if body(t, res); res.StatusCode != 200 || res.Header.Get("Content-Type") != "audio/wav" {
		t.Errorf("own message: %s", res.Status)
	}
	postForm(t, c, srv.URL+"/phone/voicemail/m1/delete", csrf, url.Values{})
	if n, o := vm.Counts("201"); n+o != 0 {
		t.Error("the message is not deleted")
	}
	if n, _ := vm.Counts("202"); n != 1 {
		t.Error("the message of an other box changed")
	}
	res, _ = c.Get(srv.URL + "/phone/calls/" + itoa(ids["c1"]) + "/recording")
	if b := body(t, res); res.StatusCode != 200 || b != "mine" {
		t.Errorf("own recording: %s %q", res.Status, b)
	}
	res, _ = c.Get(srv.URL + "/phone/calls/" + itoa(ids["c2"]) + "/recording")
	if body(t, res); res.StatusCode != http.StatusNotFound {
		t.Errorf("the recording of an other call: %s, want 404", res.Status)
	}

	// The portal session is not an administrator session.
	res, _ = c.Get(srv.URL + "/history")
	if body(t, res); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/login" {
		t.Errorf("admin page with a portal session: %s", res.Status)
	}

	// A disabled extension loses the access at the next request.
	list, _ := st.ListExtensions(ctx, tenant)
	for _, e := range list {
		if e.Number == "201" {
			e.Enabled = false
			st.UpdateExtension(ctx, tenant, e)
		}
	}
	res, _ = c.Get(srv.URL + "/phone")
	if body(t, res); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/phone/login" {
		t.Errorf("disabled extension: %s %s", res.Status, res.Header.Get("Location"))
	}
}

// TestValidForward checks the forward numbers that the portal takes.
func TestValidForward(t *testing.T) {
	for n, want := range map[string]bool{"": true, "202": true, "+15551234567": true, "*97#": true, "sip:a@b": false, "1 2": false, strings.Repeat("1", 33): false} {
		if validForward(n) != want {
			t.Errorf("validForward(%q) = %v", n, !want)
		}
	}
}

// TestClickToCall: the dial page shows the number, the button starts
// the call from the phone of the user, and a bad number is refused.
func TestClickToCall(t *testing.T) {
	dialled := make(chan string, 2)
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) {
		d.Dial = func(user, number string) error { dialled <- user + " " + number; return nil }
	})
	if _, err := st.AddExtension(context.Background(), tenant, store.Extension{Number: "201", SIPUser: "201", SIPSecret: "x", PIN: "4711", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	_, _, csrf := phoneLogIn(t, c, srv.URL, "201", "4711")
	if page := getOK(t, c, srv.URL+"/phone"); !strings.Contains(page, `href="/phone/dial"`) {
		t.Errorf("no link:\n%s", page)
	}
	page := getOK(t, c, srv.URL+"/phone/dial?number=%2B1%20(555)%20123-4567")
	if !strings.Contains(page, `value="&#43;15551234567"`) {
		t.Errorf("dial page:\n%s", page)
	}
	if page := getOK(t, c, srv.URL+"/phone/dial?number=sip:evil"); !strings.Contains(page, "The number is not valid.") {
		t.Errorf("bad number:\n%s", page)
	}
	res, err := c.PostForm(srv.URL+"/phone/dial", url.Values{"csrf": {csrf}, "number": {"+1 555 123 4567"}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/phone?done=dialing" {
		t.Fatalf("POST: %s %s", res.Status, res.Header.Get("Location"))
	}
	if got := <-dialled; got != "201 +15551234567" {
		t.Errorf("dialled %q", got)
	}
	// Without the CSRF token, no call.
	res, _ = c.PostForm(srv.URL+"/phone/dial", url.Values{"number": {"5551234567"}})
	body(t, res)
	if res.StatusCode != http.StatusForbidden || len(dialled) != 0 {
		t.Errorf("no CSRF: %s", res.Status)
	}
}

// fakeDesk keeps the keys that the portal presses on a desk phone.
type fakeDesk struct{ got []string }

// Do keeps the action.
func (f *fakeDesk) Do(_ context.Context, user, action string) error {
	f.got = append(f.got, user+" "+action)
	return nil
}

// Text is not used by the portal.
func (f *fakeDesk) Text(context.Context, string, string) error { return nil }

// TestDeskControl presses the desk phone keys from the user portal.
func TestDeskControl(t *testing.T) {
	desk := &fakeDesk{}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.Phones = desk })
	if _, err := st.AddExtension(context.Background(), tenant, store.Extension{Number: "201", SIPUser: "ann", SIPSecret: "x", PIN: "4711", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	_, _, csrf := phoneLogIn(t, c, srv.URL, "201", "4711")
	if page := getOK(t, c, srv.URL+"/phone"); !strings.Contains(page, `action="/phone/desk"`) {
		t.Fatal("no desk phone buttons")
	}
	if loc := postForm(t, c, srv.URL+"/phone/desk", csrf, url.Values{"do": {"hold"}}); loc != "/phone?done=desk" {
		t.Errorf("hold: %s", loc)
	}
	res, err := c.PostForm(srv.URL+"/phone/desk", url.Values{"do": {"dance"}, "csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown action: %s", res.Status)
	}
	if strings.Join(desk.got, ",") != "ann hold" {
		t.Errorf("keys %v", desk.got)
	}
}

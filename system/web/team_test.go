package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/system/store"
)

// fakeTeam is the SIP channel for the team page.
type fakeTeam struct {
	mu     sync.Mutex
	notes  map[string]string // the status of each SIP user
	sentTo string
	text   string
}

func (f *fakeTeam) Status(user string) (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.notes[user]; ok {
		return "open", n
	}
	return "closed", "Offline"
}

func (f *fakeTeam) SetStatus(user, _, note string, _ time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes[user] = note
}

func (f *fakeTeam) Rooms(string) []string { return []string{"sales"} }

func (f *fakeTeam) Chat(_ context.Context, _, _, to, text string) error {
	if to == "999" {
		return errors.New("no user")
	}
	f.sentTo, f.text = to, text
	return nil
}

// TestTeam checks the team page: the statuses of the colleagues, a new
// status, and a message to a room and to a user that does not exist.
func TestTeam(t *testing.T) {
	team := &fakeTeam{notes: map[string]string{"202": "On the phone"}}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.Team = team })
	ctx := context.Background()
	for _, e := range []store.Extension{
		{Number: "201", Name: "Ann", SIPUser: "201", SIPSecret: "x", PIN: "4711", Enabled: true},
		{Number: "202", Name: "Bob", SIPUser: "202", SIPSecret: "x", PIN: "4712", Enabled: true},
		{Number: "203", Name: "Cy", SIPUser: "203", SIPSecret: "x", PIN: "4713", Enabled: true},
	} {
		if _, err := st.AddExtension(ctx, tenant, e); err != nil {
			t.Fatal(err)
		}
	}
	c := client(t)
	_, _, csrf := phoneLogIn(t, c, srv.URL, "201", "4711")
	if page := getOK(t, c, srv.URL+"/phone"); !strings.Contains(page, `href="/phone/team"`) {
		t.Fatal("no link to the team page")
	}
	page := getOK(t, c, srv.URL+"/phone/team")
	for _, want := range []string{`lamp busy`, "On the phone", `lamp offline`, "Room sales"} {
		if !strings.Contains(page, want) {
			t.Errorf("team page has no %q", want)
		}
	}
	if loc := postForm(t, c, srv.URL+"/phone/status", csrf, url.Values{"note": {" In a meeting "}, "hours": {"2"}}); loc != "/phone/team?done=status" || team.notes["201"] != "In a meeting" {
		t.Errorf("status: %s %q", loc, team.notes["201"])
	}
	if loc := postForm(t, c, srv.URL+"/phone/chat", csrf, url.Values{"to": {"sales"}, "text": {"lunch?"}}); loc != "/phone/team?done=sent" || team.sentTo != "sales" || team.text != "lunch?" {
		t.Errorf("chat: %s %q %q", loc, team.sentTo, team.text)
	}
	if loc := postForm(t, c, srv.URL+"/phone/chat", csrf, url.Values{"to": {"999"}, "text": {"hi"}}); !strings.Contains(loc, "error=") {
		t.Errorf("chat to no user: %s", loc)
	}
}

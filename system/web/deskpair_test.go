package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/D-Modem/pbx/service/deskpair"
	"github.com/D-Modem/pbx/system/store"
)

// testDesks keeps the desk log-ins of a test (deskpair.Desks).
type testDesks struct {
	mu sync.Mutex
	m  map[string]string
}

// Login logs a user in at a desk.
func (d *testDesks) Login(desk, user string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.m[desk] = user
	return nil
}

// Logout logs out a desk.
func (d *testDesks) Logout(desk string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.m[desk]
	delete(d.m, desk)
	return ok
}

// DeskUser returns the user at a desk.
func (d *testDesks) DeskUser(desk string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	u, ok := d.m[desk]
	return u, ok
}

// at returns the user at a desk, or "".
func (d *testDesks) at(desk string) string { u, _ := d.DeskUser(desk); return u }

// tokenRE finds the agent token on the desk pairs page.
var tokenRE = regexp.MustCompile(`-token ([A-Za-z0-9_-]{32})`)

// TestDeskPairs adds a pair in the GUI, logs the desk in and out with
// the agent, and with log-ins to the user portal from the address of
// the pair.
func TestDeskPairs(t *testing.T) {
	cfg := deskpair.Config{File: filepath.Join(t.TempDir(), "pairs.json")}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	desks := &testDesks{m: map[string]string{}}
	m, err := deskpair.New(cfg, desks, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.DeskPairs = m })
	ctx := context.Background()
	for _, e := range []store.Extension{
		{Number: "201", SIPUser: "201", SIPSecret: "x", PIN: "4711", DirectoryUser: "ada@example.com", Enabled: true},
		{Number: "202", SIPUser: "u202", SIPSecret: "x", PIN: "4712", Enabled: true},
	} {
		if _, err := st.AddExtension(ctx, tenant, e); err != nil {
			t.Fatal(err)
		}
	}
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	res, err := c.PostForm(srv.URL+"/desk-pairs", url.Values{"csrf": {csrf}, "computer": {"pc1"}, "desk": {"desk1"}, "ip": {"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	tok := tokenRE.FindStringSubmatch(page)
	if res.StatusCode != http.StatusOK || tok == nil {
		t.Fatalf("%d\n%s", res.StatusCode, page)
	}
	if !strings.Contains(getOK(t, c, srv.URL+"/desk-pairs"), `href="/desk-pairs"`) {
		t.Error("no menu link")
	}

	// agent sends an event and returns the status.
	agent := func(token, event, user string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/desk/agent", strings.NewReader(`{"event":"`+event+`","user":"`+user+`"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		return res.StatusCode
	}
	if code := agent("bad", "login", "ada"); code != http.StatusUnauthorized {
		t.Errorf("bad token: %d", code)
	}
	if code := agent(tok[1], "login", `EXAMPLE\\ada`); code != http.StatusOK || desks.at("desk1") != "201" {
		t.Errorf("login: %d %q", code, desks.at("desk1"))
	}
	if code := agent(tok[1], "lock", "ada"); code != http.StatusOK || desks.at("desk1") != "" {
		t.Errorf("lock: %d %q", code, desks.at("desk1"))
	}
	if code := agent(tok[1], "jump", "ada"); code != http.StatusBadRequest {
		t.Errorf("bad event: %d", code)
	}

	// The user portal: the test client comes from 127.0.0.1.
	pc := client(t)
	_, _, pcsrf := phoneLogIn(t, pc, srv.URL, "202", "4712")
	if desks.at("desk1") != "u202" {
		t.Fatalf("portal log-in: %q", desks.at("desk1"))
	}
	res, err = pc.PostForm(srv.URL+"/phone/logout", url.Values{"csrf": {pcsrf}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if desks.at("desk1") != "" {
		t.Errorf("portal log-out: %q", desks.at("desk1"))
	}

	res, err = c.PostForm(srv.URL+"/desk-pairs/delete", url.Values{"csrf": {csrf}, "computer": {"pc1"}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if len(m.List()) != 0 {
		t.Error("the pair is still there")
	}
}

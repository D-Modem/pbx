package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/clients"
	"github.com/D-Modem/pbx/service/clients/clientstest"
	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/service/provision"
	"github.com/D-Modem/pbx/system/store"
	_ "github.com/D-Modem/pbx/system/store/sqlite"
	"github.com/D-Modem/pbx/system/updates"
)

// testGUI starts the GUI on a new SQLite store. It returns the server,
// the store, the tenant and a pointer to the count of reloads.
func testGUI(t *testing.T) (*httptest.Server, *store.Store, int64, *int) {
	t.Helper()
	return testGUIWith(t, nil)
}

// testGUIWith is testGUI with a function that changes the dependencies
// before the GUI starts; nil changes nothing.
func testGUIWith(t *testing.T, change func(*Deps)) (*httptest.Server, *store.Store, int64, *int) {
	t.Helper()
	return testGUIConfig(t, change, nil)
}

// testGUIConfig is testGUIWith that can also change the configuration.
//
//   - config: changes the configuration; nil for no change.
func testGUIConfig(t *testing.T, change func(*Deps), config func(*Config)) (*httptest.Server, *store.Store, int64, *int) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, err := s.Tenant(ctx, "default", true)
	if err != nil {
		t.Fatal(err)
	}
	// The lowest cost keeps the tests fast; HashPassword is tested
	// below.
	hash, err := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	clients.DummyCost = bcrypt.MinCost
	err = clientstest.Make(ctx, s,
		clientstest.User{Name: "Sydney", Password: "pw", Sysop: true},
		clientstest.User{Name: "newcaller", Password: "pw", Locked: true})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := clients.Open(ctx, s, tenant)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := provision.LoadCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	prov := provision.NewServer(s, cat, provision.Options{Addresses: provision.Addresses{SIPHost: "10.0.0.1", SIPPort: 5060}})
	reloads := new(int)
	// The fax queue: SendFax accepts a fax to a number with digits.
	var faxes []module.FaxStatus
	// One fake call, which EndCall removes.
	var mu sync.Mutex
	calls := []Call{{ID: "abc@pbx", From: "+15550001111", Trunk: "pstn", Dest: "15552234567", App: "app.worker", Start: time.Now().Add(-65 * time.Second)}}
	deps := Deps{
		Store: s, Tenant: tenant, Clients: dir, Provision: prov, Limits: &clients.Limits{Default: clients.Limit{MinutesDay: 60}, Sysops: true}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Reload: func(context.Context) error { *reloads++; return nil },
		Calls:  func() []Call { mu.Lock(); defer mu.Unlock(); return slices.Clone(calls) },
		Wallboard: func() metrics.Snapshot {
			return metrics.Snapshot{
				Calls: 3, ByOrigin: map[string]int{"trunk": 2}, Registrations: 12,
				Queues: []metrics.Queue{{Name: "support", Waiting: 2, Longest: 75 * time.Second, Members: 4, Busy: 1, Paused: 1,
					Level: 55, LevelCalls: 9, Target: 80}},
				Agents: []metrics.Agent{{Target: "sip:201", State: "wrap-up", Since: time.Now().Add(-20 * time.Second), Queues: []string{"sales", "support"}}},
				Today:  metrics.Today{Answered: 40, Missed: 3, AvgAnswer: 9 * time.Second},
			}
		},
		SendFax: func(u module.FaxUpload) (string, error) {
			if !strings.ContainsAny(u.Number, "0123456789") {
				return "", errors.New("the fax number is not valid")
			}
			mu.Lock()
			defer mu.Unlock()
			faxes = append([]module.FaxStatus{{ID: "f1", Number: u.Number, Source: "web", By: u.By, Files: len(u.Files), State: module.FaxQueued, Created: time.Now()}}, faxes...)
			return "f1", nil
		},
		Faxes:   func() []module.FaxStatus { mu.Lock(); defer mu.Unlock(); return slices.Clone(faxes) },
		Login:   func(_ context.Context, user, pw string) bool { return user == "ann" && pw == "annpw" },
		Updates: fakeUpdates(t),
		EndCall: func(id string) bool {
			mu.Lock()
			defer mu.Unlock()
			n := len(calls)
			calls = slices.DeleteFunc(calls, func(c Call) bool { return c.ID == id })
			return len(calls) < n
		},
	}
	if change != nil {
		change(&deps)
	}
	cfg := Config{PasswordHash: string(hash), Portal: true, UserPortal: true, WallboardKey: "tv-key"}
	if config != nil {
		config(&cfg)
	}
	gui, err := New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gui)
	t.Cleanup(srv.Close)
	return srv, s, tenant, reloads
}

// client returns an HTTP client with a cookie jar that does not follow
// redirects.
func client(t *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// body reads and closes a response body.
func body(t *testing.T, res *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// csrfRE finds the CSRF token in a page.
var csrfRE = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// logIn logs in and returns the CSRF token.
func logIn(t *testing.T, c *http.Client, base string) string {
	t.Helper()
	res, err := c.PostForm(base+"/login", url.Values{"user": {"admin"}, "password": {"secret"}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("login: %s", res.Status)
	}
	res, err = c.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	m := csrfRE.FindStringSubmatch(body(t, res))
	if m == nil {
		t.Fatal("no CSRF token on the status page")
	}
	return m[1]
}

func TestLoginRequired(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	c := client(t)
	for _, path := range []string{"/", "/extensions", "/trunks/new"} {
		res, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/login" {
			t.Errorf("%s: %s to %q, want a redirect to /login", path, res.Status, res.Header.Get("Location"))
		}
	}
	res, err := c.Get(srv.URL + "/static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != 200 {
		t.Errorf("style.css: %s", res.Status)
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("CSP %q", csp)
	}
}

func TestLoginBan(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	c := client(t)
	for i := range 6 {
		res, err := c.PostForm(srv.URL+"/login", url.Values{"user": {"admin"}, "password": {"wrong"}})
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		want := http.StatusUnauthorized
		if i == 5 {
			want = http.StatusTooManyRequests
		}
		if res.StatusCode != want {
			t.Fatalf("try %d: %s, want %d", i+1, res.Status, want)
		}
	}
	// The correct password does not help while the ban lasts.
	res, err := c.PostForm(srv.URL+"/login", url.Values{"user": {"admin"}, "password": {"secret"}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("login while banned: %s", res.Status)
	}
}

func TestCSRF(t *testing.T) {
	srv, s, tenant, _ := testGUI(t)
	c := client(t)
	logIn(t, c, srv.URL)
	res, err := c.PostForm(srv.URL+"/extensions", url.Values{"number": {"201"}, "sip_secret": {"x"}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a POST with no CSRF token: %s", res.Status)
	}
	if exts, _ := s.ListExtensions(context.Background(), tenant); len(exts) != 0 {
		t.Fatal("the POST with no CSRF token added an extension")
	}
}

func TestEditExtension(t *testing.T) {
	srv, s, tenant, reloads := testGUI(t)
	ctx := context.Background()
	c := client(t)
	csrf := logIn(t, c, srv.URL)

	res, err := c.PostForm(srv.URL+"/extensions", url.Values{"csrf": {csrf}, "number": {"201"}, "name": {"VG204 <port 1>"},
		"sip_secret": {"pw1"}, "enabled": {"on"}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusSeeOther || *reloads != 1 {
		t.Fatalf("add: %s, %d reloads", res.Status, *reloads)
	}
	exts, err := s.ListExtensions(ctx, tenant)
	if err != nil || len(exts) != 1 || exts[0].SIPUser != "201" || !exts[0].Enabled {
		t.Fatalf("after add: %+v %v", exts, err)
	}
	id := exts[0].ID

	// The list escapes the name.
	res, err = c.Get(srv.URL + "/extensions")
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, "VG204 &lt;port 1&gt;") {
		t.Error("the list does not show the escaped name")
	}

	// An edit with an empty password keeps the password.
	res, err = c.PostForm(srv.URL+"/extensions/"+itoa(id), url.Values{"csrf": {csrf}, "number": {"201"}, "name": {"Kitchen"}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	exts, _ = s.ListExtensions(ctx, tenant)
	if exts[0].Name != "Kitchen" || exts[0].SIPSecret != "pw1" || exts[0].Enabled {
		t.Fatalf("after edit: %+v", exts[0])
	}

	// A PIN and a new time-based secret. The form shows the link for
	// an authenticator app. An edit with empty fields keeps both.
	post := func(v url.Values) {
		t.Helper()
		v.Set("csrf", csrf)
		v.Set("number", "201")
		res, err := c.PostForm(srv.URL+"/extensions/"+itoa(id), v)
		if err != nil {
			t.Fatal(err)
		}
		if body(t, res); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("%v: %s", v, res.Status)
		}
	}
	post(url.Values{"pin": {"4321"}, "totp": {"new"}})
	post(url.Values{})
	exts, _ = s.ListExtensions(ctx, tenant)
	if exts[0].PIN != "4321" || len(exts[0].TOTP) != 32 || exts[0].SIPSecret != "pw1" {
		t.Fatalf("after the PIN edits: %+v", exts[0])
	}
	res, err = c.Get(srv.URL + "/extensions/" + itoa(id))
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, `href="otpauth://totp/D-PBX:201?issuer=D-PBX&amp;secret=`+exts[0].TOTP) {
		t.Error("the form has no otpauth link")
	}
	post(url.Values{"clear_pin": {"on"}, "totp": {"remove"}})
	if exts, _ = s.ListExtensions(ctx, tenant); exts[0].PIN != "" || exts[0].TOTP != "" {
		t.Fatalf("after remove: %+v", exts[0])
	}
	res, err = c.PostForm(srv.URL+"/extensions/"+itoa(id), url.Values{"csrf": {csrf}, "number": {"201"}, "pin": {"12ab"}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusBadRequest {
		t.Errorf("a PIN with letters: %s", res.Status)
	}

	// A form with no number is refused and shows the error.
	res, err = c.PostForm(srv.URL+"/extensions", url.Values{"csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(page, "number is required") {
		t.Fatalf("empty form: %s", res.Status)
	}

	res, err = c.PostForm(srv.URL+"/extensions/"+itoa(id)+"/delete", url.Values{"csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if exts, _ = s.ListExtensions(ctx, tenant); len(exts) != 0 {
		t.Fatal("delete did not remove the extension")
	}
}

func TestEditTrunkAndRoute(t *testing.T) {
	srv, s, tenant, _ := testGUI(t)
	ctx := context.Background()
	c := client(t)
	csrf := logIn(t, c, srv.URL)

	res, err := c.PostForm(srv.URL+"/trunks", url.Values{"csrf": {csrf}, "name": {"pstn"}, "host": {"sip.example.net"},
		"transport": {"tls"}, "codecs": {"PCMU, PCMA"}, "match": {"192.0.2.0/24 198.51.100.0/24"}, "max_calls": {"4"}, "enabled": {"on"}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	trunks, err := s.ListTrunks(ctx, tenant)
	if err != nil || len(trunks) != 1 || trunks[0].Transport != "tls" || len(trunks[0].Match) != 2 || trunks[0].MaxCalls != 4 {
		t.Fatalf("trunk %+v %v", trunks, err)
	}
	res, err = c.PostForm(srv.URL+"/trunks", url.Values{"csrf": {csrf}, "name": {"x"}, "host": {"h"}, "codecs": {"PCMU"}, "max_calls": {"-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusBadRequest {
		t.Errorf("a negative limit: %s", res.Status)
	}
	res, err = c.PostForm(srv.URL+"/trunks", url.Values{"csrf": {csrf}, "name": {"x"}, "host": {"h"}, "codecs": {"PCMU"}, "max_calls": {"4294967296"}})
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(page, "from 0 to 2147483647") {
		t.Errorf("a limit over 32 bits: %s", res.Status)
	}

	res, err = c.PostForm(srv.URL+"/routes", url.Values{"csrf": {csrf}, "context": {"incoming"}, "pattern": {"15552234567"},
		"app": {"app.dial"}, "args": {"sip:201\r\n30\r\n"}, "enabled": {"on"}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	routes, err := s.ListRoutes(ctx, tenant)
	if err != nil || len(routes) != 1 || routes[0].Direction != "in" || strings.Join(routes[0].Args, " ") != "sip:201 30" {
		t.Fatalf("route %+v %v", routes, err)
	}
	res, err = c.Get(srv.URL + "/routes/" + itoa(routes[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, "sip:201\n30\n</textarea>") {
		t.Error("the route form does not show the arguments")
	}
}

// itoa formats an id.
// TestCalls shows the calls page and ends the call.
func TestCalls(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	res, err := c.Get(srv.URL + "/calls")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{"15550001111 (pstn)", "15552234567", "app.worker", "1m5s", `http-equiv="refresh"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the calls page has no %q", want)
		}
	}
	for _, tc := range []struct{ id, done string }{{"abc@pbx", "ended"}, {"abc@pbx", "gone"}} {
		res, err := c.PostForm(srv.URL+"/calls/end", url.Values{"csrf": {csrf}, "id": {tc.id}})
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		if loc := res.Header.Get("Location"); loc != "/calls?done="+tc.done {
			t.Errorf("end %s: redirect to %q, want done=%s", tc.id, loc, tc.done)
		}
	}
	res, err = c.Get(srv.URL + "/calls")
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, "No calls now.") {
		t.Error("the call is on the page after the end")
	}
}

// TestWallboard checks the wallboard with a session, with the key and
// with no log-in.
func TestWallboard(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	c := client(t)
	for _, tc := range []struct {
		path string
		ok   bool
	}{{"/wallboard", false}, {"/wallboard?key=nope", false}, {"/wallboard?key=tv-key", true}} {
		res, err := c.Get(srv.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		page := body(t, res)
		if got := res.StatusCode == 200; got != tc.ok {
			t.Fatalf("%s: status %d", tc.path, res.StatusCode)
		}
		if tc.ok && (strings.Contains(page, "Log out") || !strings.Contains(page, "Callers waiting")) {
			t.Errorf("%s: the key page has a menu or no tiles", tc.path)
		}
	}
	logIn(t, c, srv.URL)
	res, err := c.Get(srv.URL + "/wallboard")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{`<span class="value">3</span><span class="label">Calls now`, `<span class="value">2</span><span class="label">Outside calls`,
		`tile bad"><span class="value">1m15s`, ">support<", "<td>2</td><td>1</td><td>0</td><td>1</td>", `class="bad">55% (target 80%)`,
		`<td class="state-wrap-up">Wrap-up</td><td>20s</td><td>sales, support</td>`, "Missed today", "Log out", `http-equiv="refresh"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the wallboard has no %q", want)
		}
	}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

func TestHashPassword(t *testing.T) {
	h, err := HashPassword("pw")
	if err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword([]byte(h), []byte("pw")) != nil {
		t.Fatal("the hash does not match the password")
	}
	if _, err := New(Config{PasswordHash: "plain"}, Deps{}); err == nil {
		t.Fatal("no error for a password_hash that is not a hash")
	}
}

// TestClients checks the clients page: the list, the unlock of a
// sign-up, a phone number, and the search.
func TestClients(t *testing.T) {
	srv, st, tenant, _ := testGUI(t)
	dir, err := clients.Open(context.Background(), st, tenant)
	if err != nil {
		t.Fatal(err)
	}
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	get := func(path string) string {
		t.Helper()
		res, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s", path, res.Status)
		}
		return body(t, res)
	}
	post := func(path string, v url.Values) string {
		t.Helper()
		v.Set("csrf", csrf)
		res, err := c.PostForm(srv.URL+path, v)
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: %s", path, res.Status)
		}
		return res.Header.Get("Location")
	}

	page := get("/clients")
	if !strings.Contains(page, `Sydney</a> (sysop)`) || !strings.Contains(page, "Locked") || !strings.Contains(page, "locked accounts (1)") {
		t.Fatalf("clients page:\n%s", page)
	}
	if p := get("/clients?show=pending"); strings.Contains(p, "Sydney") || !strings.Contains(p, "newcaller") {
		t.Errorf("pending list:\n%s", p)
	}
	if loc := post("/clients/newcaller/lock", url.Values{"locked": {"0"}}); !strings.Contains(loc, "done=unlocked") {
		t.Errorf("unlock: %s", loc)
	}
	if p := get("/clients?show=pending"); strings.Contains(p, "newcaller") {
		t.Error("newcaller is still locked")
	}
	if loc := post("/clients/Sydney/numbers", url.Values{"number": {"+1 555 123 4567"}}); !strings.Contains(loc, "done=added") {
		t.Errorf("add number: %s", loc)
	}
	if loc := post("/clients/nobody/numbers", url.Values{"number": {"5550000"}}); !strings.Contains(loc, "error=") {
		t.Errorf("number of an unknown client: %s", loc)
	}
	if p := get("/clients?q=1234567"); !strings.Contains(p, "+15551234567") || strings.Contains(p, "newcaller") {
		t.Errorf("search by number:\n%s", p)
	}
	if loc := post("/clients/Sydney/numbers/delete", url.Values{"number": {"+15551234567"}}); !strings.Contains(loc, "done=removed") {
		t.Errorf("remove number: %s", loc)
	}
	// The page of one client, with a session.
	start := time.Now().Add(-time.Hour)
	err = dir.AddSession(context.Background(), clients.Session{Client: "Sydney", Protocol: "ppp", Started: start, Ended: start.Add(90 * time.Second),
		Rate: "56000/41333", Modulation: "V.92", BytesIn: 1500, BytesOut: 2_500_000})
	if err != nil {
		t.Fatal(err)
	}
	if p := get("/clients/sydney"); !strings.Contains(p, "1 sessions, 1m30s, 1.5 kB from the client, 2.5 MB to the client") || !strings.Contains(p, "56000/41333 V.92") {
		t.Errorf("client page:\n%s", p)
	}
	if res, _ := c.Get(srv.URL + "/clients/nobody"); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown client: %s", res.Status)
	}
	// The online page: a session, a disconnect, and a disconnect with a
	// lock.
	ctx := context.Background()
	id, err := dir.GoOnline(ctx, clients.Session{Client: "newcaller", Caller: "5551234", Protocol: "ppp", Started: time.Now().Add(-time.Minute)}, "pbx1", 77)
	if err != nil {
		t.Fatal(err)
	}
	if p := get("/online"); !strings.Contains(p, "newcaller</a>") || !strings.Contains(p, "pbx1:77") || !strings.Contains(p, "Disconnect and lock") {
		t.Errorf("online page:\n%s", p)
	}
	if loc := post("/online/"+strconv.FormatInt(id, 10)+"/kick", url.Values{"client": {"newcaller"}, "lock": {"1"}}); !strings.Contains(loc, "done=banned") {
		t.Errorf("kick: %s", loc)
	}
	if kick, err := dir.Beat(ctx, id, 0, 0); err != nil || !kick {
		t.Errorf("the process does not see the kick: %v, %v", kick, err)
	}
	if p := get("/clients?show=pending"); !strings.Contains(p, "newcaller") {
		t.Error("the kick with a lock did not lock the account")
	}
	if p := get("/online"); !strings.Contains(p, "Ending") {
		t.Errorf("online page after the kick:\n%s", p)
	}
	if loc := post("/online/99999/kick", url.Values{}); !strings.Contains(loc, "error=") {
		t.Errorf("kick of no session: %s", loc)
	}

	// A POST without the CSRF token fails.
	res, _ := c.PostForm(srv.URL+"/clients/Sydney/lock", url.Values{"locked": {"1"}})
	body(t, res)
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("no CSRF: %s", res.Status)
	}
}

// TestPortal checks the client portal: the log-in with the password of
// the BBS, the page, the removal of a number, the separation from the
// administrator session, and the end of the access after a lock.
func TestPortal(t *testing.T) {
	srv, st, tenant, _ := testGUI(t)
	ctx := context.Background()
	dir, err := clients.Open(ctx, st, tenant)
	if err != nil {
		t.Fatal(err)
	}
	c := client(t)
	get := func(path string) *http.Response {
		t.Helper()
		res, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	login := func(user, pw string) int {
		t.Helper()
		res, err := c.PostForm(srv.URL+"/me/login", url.Values{"user": {user}, "password": {pw}})
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		return res.StatusCode
	}

	if res := get("/me"); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/me/login" {
		t.Fatalf("no session: %s %s", res.Status, res.Header.Get("Location"))
	}
	if code := login("Sydney", "wrong"); code != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", code)
	}
	if code := login("newcaller", "pw"); code != http.StatusUnauthorized {
		t.Errorf("locked account: %d", code)
	}
	if err := dir.AddNumber(ctx, "Sydney", "+1 555 123 4567"); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Minute)
	if err := dir.AddSession(ctx, clients.Session{Client: "Sydney", Protocol: "ppp", Started: start, Ended: start.Add(15 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if code := login("Sydney", "pw"); code != http.StatusSeeOther {
		t.Fatalf("login: %d", code)
	}
	res := get("/me")
	page := body(t, res)
	for _, want := range []string{"<h1>Sydney</h1>", "&#43;15551234567", "Use and limits", "60 min", "45m0s", `action="/me/logout"`} {
		if !strings.Contains(page, want) {
			t.Errorf("portal page: no %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, `href="/trunks"`) {
		t.Error("the portal page shows the administrator menu")
	}
	m := csrfRE.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no CSRF token on the portal page")
	}
	csrf := m[1]

	// The client session does not open the administrator pages.
	if res := get("/clients"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("client session on an administrator page: %s", res.Status)
	}
	post := func(path string, v url.Values) string {
		t.Helper()
		res, err := c.PostForm(srv.URL+path, v)
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		return res.Status + " " + res.Header.Get("Location")
	}
	if got := post("/me/numbers/delete", url.Values{"number": {"+15551234567"}}); !strings.Contains(got, "403") {
		t.Errorf("no CSRF: %s", got)
	}
	if got := post("/me/numbers/delete", url.Values{"csrf": {csrf}, "number": {"5550000"}}); !strings.Contains(got, "error=") {
		t.Errorf("number of someone else: %s", got)
	}
	if got := post("/me/numbers/delete", url.Values{"csrf": {csrf}, "number": {"+1 (555) 123-4567"}}); !strings.Contains(got, "done=removed") {
		t.Errorf("remove: %s", got)
	}
	if cl, _ := dir.Get(ctx, "Sydney"); len(cl.Numbers) != 0 {
		t.Errorf("numbers after the removal: %v", cl.Numbers)
	}

	// A lock ends the access at the next request.
	if err := dir.SetLocked(ctx, "Sydney", true); err != nil {
		t.Fatal(err)
	}
	if res := get("/me"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("locked client: %s", res.Status)
	}

	// The administrator session does not open the portal.
	a := client(t)
	logIn(t, a, srv.URL)
	res, err = a.Get(srv.URL + "/me")
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("administrator session on the portal: %s", res.Status)
	}
}

// postFax posts the fax form with one file.
func postFax(t *testing.T, c *http.Client, base, csrf, number, name string, data []byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("csrf", csrf)
	mw.WriteField("number", number)
	fw, _ := mw.CreateFormFile("files", name)
	fw.Write(data)
	mw.Close()
	res, err := c.Post(base+"/fax", mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// TestFax sends a fax from the fax page, and checks a bad number and an
// upload that is too large.
func TestFax(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	res, _ := c.Get(srv.URL + "/fax")
	if page := body(t, res); res.StatusCode != 200 || !strings.Contains(page, "No faxes since D-PBX started") || !strings.Contains(page, `href="/fax" aria-current="page"`) {
		t.Fatalf("GET /fax: %s\n%s", res.Status, page)
	}

	res = postFax(t, c, srv.URL, csrf, "+1 555 123 4567", "doc.pdf", []byte("%PDF-1.4"))
	body(t, res)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/fax?sent=f1" {
		t.Fatalf("POST /fax: %s %s", res.Status, res.Header.Get("Location"))
	}
	res, _ = c.Get(srv.URL + "/fax?sent=f1")
	page := body(t, res)
	if !strings.Contains(page, "The fax is in the queue") || !strings.Contains(page, "+1 555 123 4567") || !strings.Contains(page, "web: admin") || !strings.Contains(page, `http-equiv="refresh"`) {
		t.Errorf("after the upload:\n%s", page)
	}

	res = postFax(t, c, srv.URL, csrf, "call me", "doc.pdf", []byte("%PDF-1.4"))
	if page := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(page, "the fax number is not valid") || !strings.Contains(page, `value="call me"`) {
		t.Errorf("bad number: %s\n%s", res.Status, page)
	}

	res = postFax(t, c, srv.URL, csrf, "5551234", "big.pdf", make([]byte, maxFaxUpload+1))
	body(t, res)
	if res.StatusCode < 400 {
		t.Errorf("an upload over the limit: %s", res.Status)
	}
}

// fakeBroadcasts keeps one broadcast in memory.
type fakeBroadcasts struct {
	mu   sync.Mutex
	last *module.FaxBroadcast
}

func (f *fakeBroadcasts) SendFaxBroadcast(b module.FaxBroadcast) (string, error) {
	if !strings.ContainsAny(b.Numbers[0], "0123456789") {
		return "", errors.New("no fax number")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = &b
	return "b1", nil
}

func (f *fakeBroadcasts) FaxBroadcasts() []module.FaxBroadcastStatus {
	if st, ok := f.FaxBroadcast("b1"); ok {
		st.Faxes = nil
		return []module.FaxBroadcastStatus{st}
	}
	return nil
}

func (f *fakeBroadcasts) FaxBroadcast(id string) (module.FaxBroadcastStatus, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != "b1" || f.last == nil {
		return module.FaxBroadcastStatus{}, false
	}
	return module.FaxBroadcastStatus{ID: "b1", Name: f.last.Name, By: f.last.By, Total: 2, Sent: 1, Failed: 1, Done: true, Created: time.Now(),
		Faxes: []module.FaxStatus{{Number: "5551001", State: module.FaxSent, Pages: 2}, {Number: "5551002", State: module.FaxFailed, Problem: "busy"}}}, true
}

// TestFaxBroadcastPages sends a broadcast from the fax page, and checks
// its page, its CSV report and the documents of fax-on-demand.
func TestFaxBroadcastPages(t *testing.T) {
	fb := &fakeBroadcasts{}
	srv, _, _, _ := testGUIWith(t, func(d *Deps) {
		d.Broadcasts = fb
		d.FaxDocuments = func() []module.FaxDocument {
			return []module.FaxDocument{{Code: "12", Name: "prices.pdf", Asked: 3, Sent: 2}}
		}
	})
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	res, _ := c.Get(srv.URL + "/fax")
	if page := body(t, res); !strings.Contains(page, "No broadcasts since D-PBX started") || !strings.Contains(page, "prices.pdf") {
		t.Fatalf("GET /fax:\n%s", page)
	}
	post := func(numbers string) *http.Response {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		mw.WriteField("csrf", csrf)
		mw.WriteField("name", "prices")
		mw.WriteField("numbers", numbers)
		fw, _ := mw.CreateFormFile("files", "doc.pdf")
		fw.Write([]byte("%PDF-1.4"))
		mw.Close()
		res, err := c.Post(srv.URL+"/fax/broadcast", mw.FormDataContentType(), &buf)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res = post("none")
	if page := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(page, "no fax number") || !strings.Contains(page, ">none</textarea>") {
		t.Errorf("bad list: %s\n%s", res.Status, page)
	}
	res = post("5551001\n5551002")
	body(t, res)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/fax/broadcast/b1" {
		t.Fatalf("POST /fax/broadcast: %s %s", res.Status, res.Header.Get("Location"))
	}
	if fb.last.By != "admin" || len(fb.last.Files) != 1 {
		t.Errorf("broadcast %+v", fb.last)
	}
	res, _ = c.Get(srv.URL + "/fax/broadcast/b1")
	if page := body(t, res); !strings.Contains(page, "Fax broadcast prices") || !strings.Contains(page, "busy") || strings.Contains(page, `http-equiv="refresh"`) {
		t.Errorf("broadcast page:\n%s", page)
	}
	res, _ = c.Get(srv.URL + "/fax/broadcast/b1/csv")
	if csv := body(t, res); res.Header.Get("Content-Type") != "text/csv; charset=utf-8" || !strings.Contains(csv, "5551002,failed,0,0,busy,") {
		t.Errorf("csv %s %q", res.Header.Get("Content-Type"), csv)
	}
	if res, _ = c.Get(srv.URL + "/fax/broadcast/nope"); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown broadcast: %s", res.Status)
	}
	body(t, res)
}

// TestDirectoryLogin checks that Deps.Login lets a directory user in,
// and that it does not take the name of the administrator.
func TestDirectoryLogin(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	for _, c := range []struct {
		user, pw string
		code     int
	}{{"ann", "annpw", http.StatusSeeOther}, {"ann", "secret", http.StatusUnauthorized}, {"admin", "annpw", http.StatusUnauthorized}} {
		res, err := client(t).PostForm(srv.URL+"/login", url.Values{"user": {c.user}, "password": {c.pw}})
		if err != nil {
			t.Fatal(err)
		}
		if body(t, res); res.StatusCode != c.code {
			t.Errorf("%s/%s: %s, want %d", c.user, c.pw, res.Status, c.code)
		}
	}
}

// fakeUpdates returns an update checker with a fake apk: one update of
// musl until an upgrade.
func fakeUpdates(t *testing.T) *updates.Checker {
	var mu sync.Mutex
	done := false
	run := func(_ context.Context, name string, args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		switch args[0] {
		case "list":
			if done {
				return "", nil
			}
			return "musl-1.2.5-r9 x86_64 {musl} (MIT) [upgradable from: musl-1.2.5-r8]\n", nil
		case "upgrade":
			done = true
			return "(1/1) Upgrading musl\nOK\n", nil
		}
		return "", nil
	}
	apk, _ := updates.Lookup("apk")
	return updates.New(updates.Config{State: filepath.Join(t.TempDir(), "u.json")}, apk, run, slog.New(slog.DiscardHandler))
}

// TestUpdates checks for updates, shows them and installs them.
func TestUpdates(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	get := func(path string) string {
		res, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		return body(t, res)
	}
	post := func(path string) {
		res, err := c.PostForm(srv.URL+path, url.Values{"csrf": {csrf}})
		if err != nil {
			t.Fatal(err)
		}
		if body(t, res); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: %s", path, res.Status)
		}
	}
	if p := get("/updates"); !strings.Contains(p, "has not checked") {
		t.Fatalf("no first state:\n%s", p)
	}
	post("/updates/check")
	if p := get("/"); !strings.Contains(p, "1 system updates are available") || !strings.Contains(p, `class="badge">1<`) {
		t.Fatal("no banner")
	}
	if p := get("/updates"); !strings.Contains(p, "1.2.5-r8") || !strings.Contains(p, "Install 1 updates") {
		t.Fatal("no update list")
	}
	post("/updates/install")
	for i := 0; ; i++ {
		p := get("/updates")
		if strings.Contains(p, "up to date") && strings.Contains(p, "Upgrading musl") {
			break
		}
		if i == 200 {
			t.Fatalf("not installed:\n%s", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestTrunkPresetAndTest fills a new trunk from a provider preset, then
// tests the servers of a saved trunk.
func TestTrunkPresetAndTest(t *testing.T) {
	srv, s, tenant, _ := testGUIWith(t, func(d *Deps) {
		d.TestTrunk = func(_ context.Context, name string) ([]TrunkProbe, error) {
			return []TrunkProbe{{Server: "192.0.2.10:5060", Transport: "udp", RTT: 12 * time.Millisecond, Status: 200, Reason: "OK"}}, nil
		}
	})
	ctx := context.Background()
	c := client(t)
	csrf := logIn(t, c, srv.URL)

	res, err := c.Get(srv.URL + "/trunks/new?provider=flowroute&region=us-west-or")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{`value="us-west-or.sip.flowroute.com"`, `value="flowroute"`, "Flowroute: the host is", `href="/trunks/new?provider=telnyx"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the new trunk form has no %s", want)
		}
	}
	res, err = c.PostForm(srv.URL+"/trunks", url.Values{"csrf": {csrf}, "name": {"fr"}, "host": {"us-west-or.sip.flowroute.com"},
		"transport": {"auto"}, "codecs": {"PCMU"}, "gin": {"on"}, "enabled": {"on"}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	trunks, err := s.ListTrunks(ctx, tenant)
	if err != nil || len(trunks) != 1 || trunks[0].Transport != "auto" || !trunks[0].GIN {
		t.Fatalf("trunk %+v %v", trunks, err)
	}
	res, err = c.Get(srv.URL + "/trunks/" + itoa(trunks[0].ID) + "/test")
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); res.StatusCode != http.StatusOK || !strings.Contains(page, "192.0.2.10:5060") || !strings.Contains(page, "12ms") {
		t.Errorf("the test page: %s\n%s", res.Status, page)
	}

	// A Microsoft Teams trunk keeps its preset and needs the SBC name.
	res, err = c.Get(srv.URL + "/trunks/new?provider=teams")
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, `name="provider" value="teams"`) || !strings.Contains(page, `value="sip.pstnhub.microsoft.com:5061"`) {
		t.Errorf("the teams form has no preset fields")
	}
	teams := url.Values{"csrf": {csrf}, "name": {"teams"}, "host": {"sip.pstnhub.microsoft.com:5061"}, "provider": {"teams"},
		"transport": {"tls"}, "codecs": {"PCMU"}, "enabled": {"on"}}
	res, err = c.PostForm(srv.URL+"/trunks", teams)
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, "needs the SBC name") {
		t.Error("a teams trunk with no contact host: no error")
	}
	teams.Set("contact_host", "sbc.example.com")
	res, err = c.PostForm(srv.URL+"/trunks", teams)
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	trunks, err = s.ListTrunks(ctx, tenant)
	i := slices.IndexFunc(trunks, func(t store.Trunk) bool { return t.Name == "teams" })
	if err != nil || i < 0 || trunks[i].Provider != "teams" || trunks[i].ContactHost != "sbc.example.com" {
		t.Fatalf("teams trunk %+v %v", trunks, err)
	}
}

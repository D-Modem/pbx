package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	sipmsg "github.com/emiago/sipgo/sip"
	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/service/phonebook"
	"github.com/D-Modem/pbx/service/screen"
	"github.com/D-Modem/pbx/system/store"
)

// TestPrintModules checks that the built-in modules are in the list.
func TestPrintModules(t *testing.T) {
	var b strings.Builder
	printModules(&b)
	if !strings.Contains(b.String(), "app.echo") {
		t.Fatalf("app.echo is not in the list:\n%s", b.String())
	}
}

// TestRunMigrate makes a new SQLite database twice.
func TestRunMigrate(t *testing.T) {
	dsn := t.TempDir() + "/dpbx.db"
	for range 2 {
		if err := runMigrate("sqlite", dsn); err != nil {
			t.Fatal(err)
		}
	}
}

// TestServeExample loads the example configuration on a free port and
// stops.
func TestServeExample(t *testing.T) {
	cfg, err := readConfig("../../examples/dpbx.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SIP = []byte(`{"addr": "127.0.0.1:0", "users": {"201": "x"}}`)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil); err != nil {
		t.Fatal(err)
	}
}

// TestServeBadConfig checks that an unknown field is an error.
func TestServeBadConfig(t *testing.T) {
	cfg := &fileConfig{SIP: []byte(`{"adr": "127.0.0.1:0"}`)}
	if err := serve(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil); err == nil {
		t.Fatal("no error for an unknown field")
	}
}

// TestServeStore loads users, a trunk and routes from a SQLite store
// and adds them to the file configuration.
func TestServeStore(t *testing.T) {
	ctx := context.Background()
	dsn := t.TempDir() + "/dpbx.db"
	if err := runMigrate("sqlite", dsn); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := s.Tenant(ctx, "default", true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.AddExtension(ctx, tenant, store.Extension{Number: "203", SIPUser: "203", SIPSecret: "pw", Enabled: true})
	if err == nil {
		_, err = s.AddTrunk(ctx, tenant, store.Trunk{Name: "pstn", Host: "192.0.2.1", Codecs: []string{"PCMU"}, Enabled: true})
	}
	if err == nil {
		_, err = s.AddRoute(ctx, tenant, store.Route{Direction: store.DirectionIncoming, Pattern: "15552234567", App: "app.dial", Args: []string{"sip:203"}, Enabled: true})
	}
	s.Close()
	if err != nil {
		t.Fatal(err)
	}

	cfg := &fileConfig{
		SIP:    []byte(`{"addr": "127.0.0.1:0", "users": {"201": "x"}}`),
		Routes: map[string]core.Target{"600": {App: "app.echo"}},
		Store:  &storeConfig{Database: "sqlite", DSN: dsn},
	}
	n, err := loadStore(ctx, cfg)
	if err != nil || n != 3 {
		t.Fatalf("loadStore = %d, %v; want 3 entries", n, err)
	}
	var sc sip.Config
	if err := json.Unmarshal(cfg.SIP, &sc); err != nil {
		t.Fatal(err)
	}
	if sc.Users["201"] != "x" || sc.Users["203"] != "pw" || sc.Trunks["pstn"].Host != "192.0.2.1" {
		t.Errorf("sip config %+v", sc)
	}
	if cfg.Incoming["15552234567"].App != "app.dial" || cfg.Routes["600"].App != "app.echo" {
		t.Errorf("routes %v, incoming %v", cfg.Routes, cfg.Incoming)
	}

	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if err := serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil); err != nil {
		t.Fatal(err)
	}
}

// fakeChannel records a Reconfigure call.
type fakeChannel struct {
	users  map[string]string
	trunks map[string]sip.TrunkConfig
}

// Reconfigure records the users and the trunks.
func (f *fakeChannel) Reconfigure(users map[string]string, trunks map[string]sip.TrunkConfig) error {
	f.users, f.trunks = users, trunks
	return nil
}

// TestApply reads a changed configuration and applies its users,
// trunks and routes.
func TestApply(t *testing.T) {
	dp, err := core.NewDialplan(map[string]core.Target{"600": {App: "app.echo"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dp.Close()
	next := &fileConfig{
		SIP:      []byte(`{"users": {"205": "pw"}, "trunks": {"pstn": {"host": "192.0.2.1"}}}`),
		Routes:   map[string]core.Target{"601": {App: "app.echo", Args: []string{"data"}}},
		Incoming: map[string]core.Target{"15552234567": {App: "app.echo"}},
	}
	var fc fakeChannel
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := apply(context.Background(), &fc, dp, core.NewSwitch(log), func() (*fileConfig, error) { return next, nil }, log); err != nil {
		t.Fatal(err)
	}
	if fc.users["205"] != "pw" || fc.trunks["pstn"].Host != "192.0.2.1" {
		t.Errorf("Reconfigure got %v %v", fc.users, fc.trunks)
	}
	if err := dp.Route(context.Background(), new(moduletest.Call), "600"); !errors.Is(err, core.ErrNoRoute) {
		t.Errorf("600 after the reload: %v, want no route", err)
	}

	// The screen comes with a reload, stays the same object on the next
	// reload, and goes when the object goes.
	next.Screen = &screen.Config{Block: []string{"+1900*"}}
	reload := func(c *fileConfig) error {
		return apply(context.Background(), &fc, dp, core.NewSwitch(log), func() (*fileConfig, error) { return c, nil }, log)
	}
	if err := reload(next); err != nil {
		t.Fatal(err)
	}
	first := dp.Screener()
	if first == nil {
		t.Fatal("no screen after the reload")
	}
	next.Screen.MinAttest = "B"
	if err := reload(next); err != nil || dp.Screener() != first {
		t.Fatalf("the screen changed: %v", err)
	}
	next.Screen.MinAttest = "Z"
	if err := reload(next); err == nil {
		t.Error("a bad screen is accepted")
	}
	next.Screen = nil
	if err := reload(next); err != nil || dp.Screener() != nil {
		t.Fatalf("the screen stays: %v", err)
	}

	// The emergency handling comes and goes with a reload; a bad one
	// changes nothing.
	next.Emergency = &core.Emergency{Route: core.Target{App: "app.echo"}, Outside: core.Target{App: "app.hangup"}}
	if err := reload(next); err != nil || len(dp.EmergencyNumbers()) != 2 {
		t.Fatalf("emergency: %v %v", err, dp.EmergencyNumbers())
	}
	next.Emergency = &core.Emergency{Numbers: []string{"9-1-1"}, Route: core.Target{App: "app.echo"}}
	if err := reload(next); err == nil || len(dp.EmergencyNumbers()) != 2 {
		t.Error("a bad emergency number is accepted")
	}
	next.Emergency = nil
	if err := reload(next); err != nil || dp.EmergencyNumbers() != nil {
		t.Fatalf("emergency stays: %v", err)
	}

	bad := &fileConfig{SIP: []byte(`{"user": {}}`)}
	if err := apply(context.Background(), &fc, dp, core.NewSwitch(log), func() (*fileConfig, error) { return bad, nil }, log); err == nil {
		t.Error("no error for an unknown field")
	}
}

// freePort returns a free TCP port on the loopback address.
func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// TestGUIAddsUser adds an extension in the web GUI and registers a SIP
// phone with it, with no restart.
func TestGUIAddsUser(t *testing.T) {
	dir := t.TempDir()
	hash, err := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	sipAddr, webAddr := freeUDP(t), freePort(t)
	file := fmt.Sprintf(`{"sip": {"addr": %q}, "routes": {"600": {"app": "app.echo"}},
		"store": {"database": "sqlite", "dsn": %q},
		"web": {"addr": %q, "password_hash": %q}}`, sipAddr, dir+"/dpbx.db", webAddr, hash)
	path := dir + "/dpbx.json"
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, func() (*fileConfig, error) { return readConfig(path) })
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	// Log in and add extension 205.
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	base := "http://" + webAddr
	var res *http.Response
	// The GUI starts after the migrations of the new database, which
	// can take seconds on a busy CI machine with -race.
	for range 500 {
		if res, err = c.PostForm(base+"/login", url.Values{"user": {"admin"}, "password": {"secret"}}); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	m := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindSubmatch(page)
	if m == nil {
		t.Fatalf("no CSRF token after the login: %s", res.Status)
	}
	res, err = c.PostForm(base+"/extensions", url.Values{"csrf": {string(m[1])}, "number": {"205"}, "sip_secret": {"pw205"}, "enabled": {"on"}})
	if err != nil {
		t.Fatal(err)
	}
	page, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(page), "D-PBX uses the new configuration") {
		t.Fatalf("after the save: %s\n%s", res.Status, page)
	}

	// Register as 205.
	ua, _ := sipgo.NewUA()
	defer ua.Close()
	cli, _ := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	host, port, _ := net.SplitHostPort(sipAddr)
	p, _ := strconv.Atoi(port)
	req := sipmsg.NewRequest(sipmsg.REGISTER, sipmsg.Uri{User: "205", Host: host, Port: p})
	req.AppendHeader(sipmsg.NewHeader("Contact", "<sip:205@127.0.0.1:5999>"))
	rctx, rcancel := context.WithTimeout(ctx, 5*time.Second)
	defer rcancel()
	r, err := cli.Do(rctx, req)
	if err == nil && r.StatusCode == 401 {
		r, err = cli.DoDigestAuth(rctx, req, r, sipgo.DigestAuth{Username: "205", Password: "pw205"})
	}
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("REGISTER as 205: %v %v", r, err)
	}
}

// freeUDP returns a free UDP port on the loopback address.
func freeUDP(t *testing.T) string {
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().String()
}

// TestHashPassword hashes a password from the input.
func TestHashPassword(t *testing.T) {
	var out strings.Builder
	if err := hashPassword(strings.NewReader("pw\n"), &out); err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword([]byte(strings.TrimSpace(out.String())), []byte("pw")) != nil {
		t.Fatalf("the hash %q does not match", out.String())
	}
	if err := hashPassword(strings.NewReader(""), &out); err == nil {
		t.Fatal("no error for an empty input")
	}
}

// TestGUIExample checks that the GUI example file parses.
func TestGUIExample(t *testing.T) {
	cfg, err := readConfig("../../examples/dpbx-gui.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Web == nil || cfg.Store == nil {
		t.Fatal("the example has no web or no store")
	}
}

// TestPhonebook checks the merge of the file contacts and the store
// extensions, and that a reload gives the phonebook to the switch.
func TestPhonebook(t *testing.T) {
	cfg := &fileConfig{
		Phonebook:     &phonebook.Config{Contacts: []module.Contact{{Name: "Front Desk", Number: "200"}, {Name: "Desk 201", Number: "201"}}},
		storeContacts: []module.Contact{{Name: "Ada Lovelace", Number: "201"}, {Name: "Jasper Kay", Number: "202"}},
	}
	if err := buildPhonebook(cfg); err != nil {
		t.Fatal(err)
	}
	if n, _ := cfg.book.Name("201"); n != "Desk 201" || len(cfg.book.Contacts()) != 3 {
		t.Errorf("merge: %v", cfg.book.Contacts())
	}
	cfg.Phonebook.NoUsers = true
	if err := buildPhonebook(cfg); err != nil || len(cfg.book.Contacts()) != 2 {
		t.Errorf("no users: %v %v", err, cfg.book.Contacts())
	}
	if err := buildPhonebook(&fileConfig{Phonebook: &phonebook.Config{Contacts: []module.Contact{{Name: "x"}}}}); err == nil {
		t.Error("a contact with no number passed")
	}

	dp, err := core.NewDialplan(map[string]core.Target{"600": {App: "app.echo"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dp.Close()
	log := slog.New(slog.DiscardHandler)
	sw := core.NewSwitch(log)
	next := &fileConfig{Phonebook: &phonebook.Config{Contacts: []module.Contact{{Name: "Front Desk", Number: "200"}}}}
	if err := apply(context.Background(), &fakeChannel{}, dp, sw, func() (*fileConfig, error) { return next, nil }, log); err != nil {
		t.Fatal(err)
	}
	if n, ok := sw.Name("200"); !ok || n != "Front Desk" {
		t.Errorf("after reload: %q %v", n, ok)
	}
	if err := apply(context.Background(), &fakeChannel{}, dp, sw, func() (*fileConfig, error) { return &fileConfig{}, nil }, log); err != nil {
		t.Fatal(err)
	}
	if _, ok := sw.Name("200"); ok {
		t.Error("the phonebook stays after it was removed")
	}
}

// TestConsoleSetting checks the "console" object: the look, the dim
// time and the errors.
func TestConsoleSetting(t *testing.T) {
	var f *consoleFile
	if h, d, err := f.setting(); err != nil || d != 0 || h.Title != "" {
		t.Fatalf("no console object: %+v %v %v", h, d, err)
	}
	half, zero, neg := 0.5, 0.0, -1.0
	f = &consoleFile{Title: "ISP", Color: "blue", Hide: []string{"web"}, DimMinutes: &half}
	h, d, err := f.setting()
	if err != nil || h.Title != "ISP" || d != 30*time.Second {
		t.Fatalf("got %+v %v %v", h, d, err)
	}
	f.DimMinutes = &zero
	if _, d, _ := f.setting(); d >= 0 {
		t.Errorf("dim_minutes 0 gives %v, want never", d)
	}
	for _, bad := range []*consoleFile{{DimMinutes: &neg}, {Color: "pink"}, {Hide: []string{"clock"}}} {
		if _, _, err := bad.setting(); err == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
}

package deskpair

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeDesks keeps the log-ins in a map.
type fakeDesks map[string]string

// Login logs a user in at a desk (Desks).
func (f fakeDesks) Login(desk, user string) error { f[desk] = user; return nil }

// Logout logs out a desk (Desks).
func (f fakeDesks) Logout(desk string) bool { _, ok := f[desk]; delete(f, desk); return ok }

// DeskUser returns the user at a desk (Desks).
func (f fakeDesks) DeskUser(desk string) (string, bool) { u, ok := f[desk]; return u, ok }

// hash returns the SHA-256 of a token in hex.
func hash(t string) string { s := sha256.Sum256([]byte(t)); return hex.EncodeToString(s[:]) }

// newManager returns a manager with one configured pair (pc1, desk1,
// 10.0.0.5, token "secret") and a clock that the test moves.
func newManager(t *testing.T, lock string) (*Manager, fakeDesks, *time.Time) {
	t.Helper()
	cfg := Config{File: filepath.Join(t.TempDir(), "pairs.json"), Lock: lock,
		Pairs: []Pair{{Computer: "pc1", Desk: "desk1", IP: "10.0.0.5", Token: hash("secret")}}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	desks := fakeDesks{}
	m, err := New(cfg, desks, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	return m, desks, &now
}

func TestValidate(t *testing.T) {
	bad := []Config{
		{Lock: "maybe"},
		{Alive: -1},
		{Pairs: []Pair{{Computer: "pc1"}}},
		{Pairs: []Pair{{Computer: "pc1", Desk: "d1", Token: "short"}}},
		{Pairs: []Pair{{Computer: "pc1", Desk: "d1", IP: "x"}}},
		{Pairs: []Pair{{Computer: "pc1", Desk: "d1"}, {Computer: "pc2", Desk: "d1"}}},
		{Pairs: []Pair{{Computer: "pc1", Desk: "d1", IP: "10.0.0.1"}, {Computer: "pc2", Desk: "d2", IP: "10.0.0.1"}}},
	}
	for i, c := range bad {
		if c.Validate() == nil {
			t.Errorf("%d: no error", i)
		}
	}
	ok := Config{Pairs: []Pair{{Computer: "pc1", Desk: "d1"}, {Computer: "pc2", Desk: "d2"}}}
	if err := ok.Validate(); err != nil || ok.Lock != "logout" || ok.Alive != defaultAlive || !ok.Pairs[0].Config {
		t.Errorf("%v %+v", err, ok)
	}
}

func TestAgent(t *testing.T) {
	m, desks, _ := newManager(t, "")
	if _, ok := m.ByToken("wrong"); ok {
		t.Fatal("wrong token found a pair")
	}
	p, ok := m.ByToken("secret")
	if !ok || p.Computer != "pc1" {
		t.Fatalf("%v %+v", ok, p)
	}
	must := func(ev, user, want string) {
		t.Helper()
		if err := m.Agent(p, ev, user); err != nil {
			t.Fatal(err)
		}
		if got := desks["desk1"]; got != want {
			t.Fatalf("after %s: desk1 has %q, want %q", ev, got, want)
		}
	}
	must(EventLogin, "201", "201")
	must(EventLock, "201", "")
	must(EventUnlock, "201", "201")
	must(EventLogin, "202", "202") // a new user at the computer
	if d, ok := m.DeskOf("202"); !ok || d != "desk1" {
		t.Errorf("DeskOf 202: %q %v", d, ok)
	}
	if _, ok := m.DeskOf("201"); ok {
		t.Error("DeskOf 201 after the new user")
	}
	must(EventLogout, "202", "")
	if err := m.Agent(p, "dance", "201"); err == nil {
		t.Error("an unknown event gave no error")
	}
}

func TestAgentKeepsPhoneLogin(t *testing.T) {
	m, desks, _ := newManager(t, "")
	p, _ := m.ByToken("secret")
	_ = m.Agent(p, EventLogin, "201")
	// The user logs out at the phone (*45), and another user logs in
	// there. The agent does not log the other user out.
	desks["desk1"] = "305"
	_ = m.Agent(p, EventAlive, "201")
	_ = m.Agent(p, EventLock, "201")
	if desks["desk1"] != "305" {
		t.Errorf("desk1 has %q", desks["desk1"])
	}
	// After a restart of D-PBX, "alive" logs in again.
	m.state = map[string]*state{}
	delete(desks, "desk1")
	_ = m.Agent(p, EventAlive, "201")
	if desks["desk1"] != "201" {
		t.Errorf("desk1 has %q after alive", desks["desk1"])
	}
	// A computer user that is not a user of D-PBX frees the desk.
	_ = m.Agent(p, EventLogin, "")
	if _, ok := desks["desk1"]; ok {
		t.Error("desk1 has a user")
	}
}

func TestLockKeep(t *testing.T) {
	m, desks, _ := newManager(t, "keep")
	p, _ := m.ByToken("secret")
	_ = m.Agent(p, EventLogin, "201")
	_ = m.Agent(p, EventLock, "201")
	if desks["desk1"] != "201" {
		t.Error("a lock logged out the desk")
	}
}

func TestExpire(t *testing.T) {
	m, desks, now := newManager(t, "")
	p, _ := m.ByToken("secret")
	_ = m.Agent(p, EventLogin, "201")
	*now = now.Add(4 * time.Minute)
	_ = m.Agent(p, EventAlive, "201")
	*now = now.Add(4 * time.Minute)
	m.expire()
	if desks["desk1"] != "201" {
		t.Fatal("expired too soon")
	}
	*now = now.Add(2 * time.Minute)
	m.expire()
	if _, ok := desks["desk1"]; ok {
		t.Error("the log-in did not expire")
	}
}

func TestWeb(t *testing.T) {
	m, desks, _ := newManager(t, "")
	m.Web("10.0.0.9", "201", true)
	if len(desks) != 0 {
		t.Fatal("an unpaired address logged in a desk")
	}
	m.Web("::ffff:10.0.0.5", "201", true)
	if desks["desk1"] != "201" {
		t.Fatalf("desk1 has %q", desks["desk1"])
	}
	m.expire() // a web log-in does not expire with the agent clock
	m.Web("10.0.0.5", "202", false)
	if desks["desk1"] != "201" {
		t.Fatal("the log-out of another user logged out the desk")
	}
	m.Web("10.0.0.5", "201", false)
	if _, ok := desks["desk1"]; ok {
		t.Error("the log-out did not log out the desk")
	}
}

func TestGUIPairs(t *testing.T) {
	m, desks, _ := newManager(t, "")
	if _, err := m.Add(Pair{Computer: "pc2", Desk: "desk1"}); err == nil {
		t.Fatal("a second pair of desk1 was added")
	}
	tok, err := m.Add(Pair{Computer: "pc2", Desk: "desk2", IP: "10.0.0.6"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(m.cfg.File)
	if fi, _ := os.Stat(m.cfg.File); fi.Mode().Perm() != 0o600 || len(b) == 0 {
		t.Errorf("file mode %v", fi.Mode())
	}
	p, ok := m.ByToken(tok)
	if !ok || p.Desk != "desk2" {
		t.Fatal("the new token finds no pair")
	}
	tok2, err := m.NewToken("pc2")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.ByToken(tok); ok {
		t.Error("the old token still works")
	}
	if _, ok := m.ByToken(tok2); !ok {
		t.Error("the new token does not work")
	}
	if _, err := m.NewToken("pc1"); err == nil {
		t.Error("a pair of the configuration got a new token")
	}
	// A new manager reads the file.
	m2, err := New(m.cfg, desks, m.log)
	if err != nil || len(m2.List()) != 2 {
		t.Fatalf("%v %+v", err, m2.List())
	}
	_ = m.Agent(p, EventLogin, "201")
	if err := m.Remove("pc2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := desks["desk2"]; ok {
		t.Error("the removed pair did not log out its desk")
	}
	if err := m.Remove("pc1"); err == nil {
		t.Error("a pair of the configuration was removed")
	}
	l := m.List()
	if len(l) != 1 || l[0].Token != "" || !l[0].Agent {
		t.Errorf("%+v", l)
	}
}

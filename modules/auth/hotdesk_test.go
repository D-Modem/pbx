package auth

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/pin"
)

// deskHost is the test host with hot-desk log-ins.
type deskHost struct {
	testHost
	*core.Switch
}

// Credentials returns the user of testHost; the Switch has its own.
func (h deskHost) Credentials(user string) (module.Credentials, bool) {
	return h.testHost.Credentials(user)
}

// newHotDesk makes app.hotdesk with short waits and a file in a test
// directory.
func newHotDesk(t *testing.T, sw *core.Switch, cfg Config) *App {
	t.Helper()
	a := &App{info: hotDeskInfo, cfg: cfg}
	if a.cfg.File == "" {
		a.cfg.File = filepath.Join(t.TempDir(), "hotdesk.json")
	}
	h := deskHost{testHost{module.Credentials{PIN: "4321"}}, sw}
	if err := a.Provision(h); err != nil {
		t.Fatal(err)
	}
	a.cfg.Tries, a.wait, a.failTime = 1, 300*time.Millisecond, 20*time.Millisecond
	a.pin = new(pin.Checker)
	return a
}

// TestHotDesk checks a log-in, a toggle that logs out, and the file
// that keeps the log-ins over a restart.
func TestHotDesk(t *testing.T) {
	sw := core.NewSwitch(nil)
	a := newHotDesk(t, sw, Config{Desks: []string{"desk"}})
	desk := guard.Caller{Authenticated: true, User: "desk1"}

	if err, c := runAs(t, a, desk, "201#4321#"); err != nil || c.Cause != causeNormal {
		t.Fatalf("login: %v cause %d", err, c.Cause)
	}
	if u, ok := sw.DeskUser("desk1"); !ok || u != "201" {
		t.Fatalf("desk1 has %q %v", u, ok)
	}
	if d, ok := sw.UserDesk("201"); !ok || d != "desk1" {
		t.Fatalf("201 at %q %v", d, ok)
	}

	// A restart reads the file.
	sw2 := core.NewSwitch(nil)
	newHotDesk(t, sw2, Config{File: a.cfg.File})
	if u, ok := sw2.DeskUser("desk1"); !ok || u != "201" {
		t.Fatalf("after restart: desk1 has %q %v", u, ok)
	}

	// The dialplan gives the call from the desk the user as caller,
	// so the next call (the toggle) comes as 201 at desk1.
	at := guard.Caller{Authenticated: true, User: "201", Desk: "desk1"}
	if err, c := runAs(t, a, at, ""); err != nil || c.Cause != causeNormal {
		t.Fatalf("toggle: %v cause %d", err, c.Cause)
	}
	if _, ok := sw.DeskUser("desk1"); ok {
		t.Fatal("toggle did not log out")
	}
	if got := newHotDesk(t, core.NewSwitch(nil), Config{File: a.cfg.File}).Logins(); len(got) != 0 {
		t.Fatalf("file after logout: %v", got)
	}

	// A wrong PIN, a phone that is not a desk, and a trunk call.
	if err, c := runAs(t, a, desk, "201#1111#"); err != nil || c.Cause != causeRejected {
		t.Fatalf("bad PIN: %v cause %d", err, c.Cause)
	}
	if err, c := runAs(t, a, guard.Caller{Authenticated: true, User: "202"}, "201#4321#"); err != nil || c.Cause != causeRejected || c.Answered {
		t.Fatalf("not a desk: %v cause %d", err, c.Cause)
	}
	if err, c := runAs(t, a, guard.Caller{User: "desk9", Trunk: "pstn"}, "201#4321#"); err != nil || c.Answered {
		t.Fatalf("trunk: %v answered %v", err, c.Answered)
	}
	if _, ok := sw.DeskUser("desk1"); ok {
		t.Fatal("a failed log-in logged in")
	}
	if err, _ := runAs(t, a, desk, "", "sideways"); err == nil {
		t.Error("bad mode passed")
	}
}

// TestHotDeskUntil checks the end of a log-in from Hours and Logout.
func TestHotDeskUntil(t *testing.T) {
	now := time.Date(2027, 1, 5, 22, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		hours  int
		logout string
		want   time.Time
	}{
		{0, "", time.Time{}},
		{8, "", now.Add(8 * time.Hour)},
		{0, "03:00", time.Date(2027, 1, 6, 3, 0, 0, 0, time.UTC)},
		{0, "23:30", time.Date(2027, 1, 5, 23, 30, 0, 0, time.UTC)},
		{2, "03:00", now.Add(2 * time.Hour)},
		{12, "03:00", time.Date(2027, 1, 6, 3, 0, 0, 0, time.UTC)},
	} {
		a := &App{cfg: Config{Hours: tc.hours, Logout: tc.logout}}
		if got := a.until(now); !got.Equal(tc.want) {
			t.Errorf("hours %d logout %q: %v, want %v", tc.hours, tc.logout, got, tc.want)
		}
	}
	a := &App{info: hotDeskInfo}
	a.cfg.Logout = "25:00"
	if err := a.Provision(deskHost{testHost{}, core.NewSwitch(nil)}); err == nil {
		t.Error("logout 25:00 passed")
	}
}

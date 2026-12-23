package core

import (
	"strconv"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestHotDesks checks that a user is at one desk and a desk has one
// user, and that a log-in ends at its Until.
func TestHotDesks(t *testing.T) {
	now := time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	sw := NewSwitch(nil)
	sw.hotDesks.now = func() time.Time { return now }

	sw.HotLogin(module.HotDesk{Desk: "desk1", User: "201"})
	sw.HotLogin(module.HotDesk{Desk: "desk2", User: "202", Until: now.Add(time.Hour)})
	if u, ok := sw.DeskUser("desk1"); !ok || u != "201" {
		t.Fatalf("desk1: %q %v", u, ok)
	}
	// 201 moves to desk2; 202 leaves desk2.
	sw.HotLogin(module.HotDesk{Desk: "desk2", User: "201"})
	if _, ok := sw.DeskUser("desk1"); ok {
		t.Error("201 is still at desk1")
	}
	if _, ok := sw.UserDesk("202"); ok {
		t.Error("202 is still at desk2")
	}
	if got := sw.HotDesks(); len(got) != 1 || got[0].Desk != "desk2" || got[0].User != "201" || !got[0].Since.Equal(now) {
		t.Fatalf("logins: %+v", got)
	}
	if u, ok := sw.HotLogout("desk2"); !ok || u != "201" {
		t.Fatalf("logout: %q %v", u, ok)
	}
	if _, ok := sw.HotLogout("desk2"); ok {
		t.Error("second logout found a user")
	}

	// An expired log-in is gone.
	sw.HotLogin(module.HotDesk{Desk: "desk3", User: "203", Until: now.Add(time.Minute)})
	now = now.Add(time.Minute)
	if _, ok := sw.UserDesk("203"); ok {
		t.Error("expired log-in found")
	}
	if len(sw.HotDesks()) != 0 {
		t.Error("expired log-in listed")
	}
}

// TestDeskCaller checks that a call from a desk with a user comes from
// the user, with the name of the phonebook, and other calls do not
// change.
func TestDeskCaller(t *testing.T) {
	d, err := NewDialplanContexts(map[string]Context{
		ContextLocal: {Routes: map[string]Target{"600": to("local")}},
		"lobby":      {Routes: map[string]Target{"600": to("lobby")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	sw := NewSwitch(nil)
	d.SetHotDesks(sw)
	d.SetPhonebook(namesBook{})
	sw.HotLogin(module.HotDesk{Desk: "desk1", User: "+15551234567"})

	r := route(t, d, &guard.Caller{Authenticated: true, User: "desk1", Name: "Desk 1"}, "600")
	if c := r.caller; c.User != "+15551234567" || c.Desk != "desk1" || c.Name != "Supplier" || r.args[0] != "local" {
		t.Errorf("desk call: %+v %q", c, r.args[0])
	}
	// The context of the device stays.
	if r := route(t, d, &guard.Caller{Authenticated: true, User: "desk1", Context: "lobby"}, "600"); r.args[0] != "lobby" || r.caller.Desk != "desk1" {
		t.Errorf("desk context: %+v %q", r.caller, r.args[0])
	}
	// A trunk caller with the same number is not the desk.
	if r := route(t, d, &guard.Caller{User: "desk1", Trunk: "t", Context: ContextLocal}, "600"); r.caller.Desk != "" {
		t.Errorf("trunk call: %+v", r.caller)
	}
	if r := route(t, d, &guard.Caller{Authenticated: true, User: "desk2"}, "600"); r.caller.User != "desk2" || r.caller.Desk != "" {
		t.Errorf("free desk: %+v", r.caller)
	}
}

// BenchmarkDeskUser measures the lookup that each call from a local
// phone makes, with 1000 desks in use.
func BenchmarkDeskUser(b *testing.B) {
	sw := NewSwitch(nil)
	for i := range 1000 {
		sw.HotLogin(module.HotDesk{Desk: "desk" + strconv.Itoa(i), User: strconv.Itoa(1000 + i)})
	}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			sw.DeskUser("desk500")
		}
	})
}

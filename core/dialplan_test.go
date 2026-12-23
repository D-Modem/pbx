package core

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	_ "github.com/D-Modem/pbx/modules/echo"
	"github.com/D-Modem/pbx/service/guard"
)

var _ module.Call = (*moduletest.Call)(nil)

func TestDialplanNoRoute(t *testing.T) {
	d, err := NewDialplan(map[string]Target{"600": {App: "app.echo"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	c := new(moduletest.Call)
	if err := d.Route(context.Background(), c, "999"); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("err %v, want ErrNoRoute", err)
	}
	if c.Cause != CauseUnallocated {
		t.Fatalf("cause %d, want %d", c.Cause, CauseUnallocated)
	}
}

func TestDialplanUnknownApp(t *testing.T) {
	if _, err := NewDialplan(map[string]Target{"1": {App: "app.nothing"}}, nil); err == nil {
		t.Fatal("no error for an app that is not in the binary")
	}
}

// TestDialplanIncoming checks that a call from a trunk uses the
// incoming routes, and that a call from a user uses the local routes.
func TestDialplanIncoming(t *testing.T) {
	d, err := NewDialplanIn(
		map[string]Target{"_1NXXNXXXXXX": {App: "app.echo", Args: []string{"local"}}},
		map[string]Target{"15552234567": {App: "app.echo", Args: []string{"did"}}},
		nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	user := new(moduletest.Call)
	trunk := &moduletest.Call{From: &guard.Caller{User: "+15550001111", Trunk: "pstn"}}
	if tg, _ := d.lookupCall(user, "15552234567"); tg.Args[0] != "local" {
		t.Errorf("a user call went to %v", tg.Args)
	}
	if tg, _ := d.lookupCall(trunk, "15552234567"); tg.Args[0] != "did" {
		t.Errorf("a trunk call went to %v", tg.Args)
	}
	if _, ok := d.lookupCall(trunk, "15552234568"); ok {
		t.Error("a trunk call used a local route")
	}
	if len(d.apps) != 1 {
		t.Errorf("%d app instances, want 1", len(d.apps))
	}
}

// TestDialplanSetRoutes changes the routes while calls look them up.
// The app instance stays the same.
func TestDialplanSetRoutes(t *testing.T) {
	d, err := NewDialplan(map[string]Target{"600": {App: "app.echo", Args: []string{"old"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	app := d.apps["app.echo"]
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 1000 {
			d.lookupCall(new(moduletest.Call), "600")
		}
	}()
	if err := d.SetRoutes(map[string]Target{"600": {App: "app.echo", Args: []string{"new"}}}, nil); err != nil {
		t.Fatal(err)
	}
	<-done
	if tg, _ := d.lookupCall(new(moduletest.Call), "600"); tg.Args[0] != "new" {
		t.Errorf("600 went to %v after SetRoutes", tg.Args)
	}
	if d.apps["app.echo"] != app {
		t.Error("SetRoutes loaded app.echo again")
	}
	if err := d.SetRoutes(map[string]Target{"1": {App: "app.nothing"}}, nil); err == nil {
		t.Error("no error for an app that is not in the binary")
	}
	if tg, _ := d.lookupCall(new(moduletest.Call), "600"); tg.Args[0] != "new" {
		t.Error("a failed SetRoutes changed the routes")
	}
}

// lookupCall finds the target for a call in the context of its caller.
func (d *Dialplan) lookupCall(c module.Call, dest string) (Target, bool) {
	return d.lookup(contextOf(c.Caller()), dest)
}

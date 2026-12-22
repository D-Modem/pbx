package core

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	_ "github.com/D-Modem/pbx/modules/echo"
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

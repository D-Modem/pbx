package core

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	_ "github.com/D-Modem/pbx/modules/echo"
)

// rejectCall records the hangup cause.
type rejectCall struct{ cause int }

func (c *rejectCall) ID() string                            { return "t" }
func (c *rejectCall) Media() media.Endpoint                 { return nil }
func (c *rejectCall) Hangup(_ context.Context, n int) error { c.cause = n; return nil }
func (c *rejectCall) Answer(context.Context) error          { return nil }
func (c *rejectCall) SetMode(media.Mode) error              { return nil }

var _ module.Call = (*rejectCall)(nil)

func TestDialplanNoRoute(t *testing.T) {
	d, err := NewDialplan(map[string]Target{"600": {App: "app.echo"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	c := new(rejectCall)
	if err := d.Route(context.Background(), c, "999"); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("err %v, want ErrNoRoute", err)
	}
	if c.cause != CauseUnallocated {
		t.Fatalf("cause %d, want %d", c.cause, CauseUnallocated)
	}
}

func TestDialplanUnknownApp(t *testing.T) {
	if _, err := NewDialplan(map[string]Target{"1": {App: "app.nothing"}}, nil); err == nil {
		t.Fatal("no error for an app that is not in the binary")
	}
}

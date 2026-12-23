package core

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/D-Modem/pbx/module"
)

// TestMonitors checks that Spy joins the newest call of a user, and
// that a withdrawn call is gone.
func TestMonitors(t *testing.T) {
	s := NewSwitch(slog.New(slog.DiscardHandler))
	var got []string
	join := func(name string) func(context.Context, module.Spy) error {
		return func(context.Context, module.Spy) error { got = append(got, name); return nil }
	}
	w1 := s.Watch("201", join("first"))
	w2 := s.Watch("201", join("second"))
	ctx := context.Background()
	s.Spy(ctx, "201", module.Spy{})
	w2()
	s.Spy(ctx, "201", module.Spy{})
	w1()
	if err := s.Spy(ctx, "201", module.Spy{}); !errors.Is(err, module.ErrNotMonitored) {
		t.Errorf("no call: %v", err)
	}
	if len(got) != 2 || got[0] != "second" || got[1] != "first" {
		t.Errorf("joins %v", got)
	}
	if len(s.monitors.calls) != 0 {
		t.Errorf("entries stay: %v", s.monitors.calls)
	}
}

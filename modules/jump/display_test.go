package jump

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// screenCall is a test call with a display.
type screenCall struct {
	moduletest.Call
	shown []string
	err   error
}

func (c *screenCall) ShowText(_ context.Context, lines []string) error {
	c.shown = lines
	return c.err
}

// TestDisplay shows text and goes to the next route.
func TestDisplay(t *testing.T) {
	c := &screenCall{}
	err := new(Display).Run(context.Background(), c, []string{"Welcome", "to the BBS", "next=5552000", "context=bbs"})
	var g *module.Goto
	if !errors.As(err, &g) || g.Exten != "5552000" || g.Context != "bbs" {
		t.Fatalf("err %v", err)
	}
	if !slices.Equal(c.shown, []string{"Welcome", "to the BBS"}) {
		t.Errorf("shown %q", c.shown)
	}
	// A phone with no screen: the call goes on.
	c = &screenCall{err: module.ErrNoScreen}
	if err := new(Display).Run(context.Background(), c, []string{"x", "next=1"}); !errors.As(err, &g) {
		t.Errorf("err %v", err)
	}
	// A call with no Screen at all.
	if err := new(Display).Run(context.Background(), &moduletest.Call{}, []string{"x"}); err != nil {
		t.Errorf("err %v", err)
	}
	if err := new(Display).Run(context.Background(), c, []string{"context=x"}); err == nil || errors.As(err, &g) {
		t.Errorf("context without next: %v", err)
	}
}

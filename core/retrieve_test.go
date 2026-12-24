package core

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// retrieveApp stands in for app.retrieve of modules/dial, which the
// core tests do not link.
type retrieveApp struct{}

var retrieveInfo = module.Info{ID: RetrieveApp, New: func() module.Module { return retrieveApp{} }}

func init() { module.Register(retrieveInfo) }

func (retrieveApp) ModuleInfo() module.Info { return retrieveInfo }
func (retrieveApp) Run(_ context.Context, c module.Call, args []string) error {
	return &ran{args: args, caller: c.Caller()}
}

// replacingCall is a call with a Replaces header.
type replacingCall struct {
	moduletest.Call
	id string
}

func (c *replacingCall) Replaces() string { return c.id }

// TestRouteReplacing checks that a call that replaces a leg runs
// app.retrieve with the ID of the leg, and not the route of its
// number. A usual call runs its route.
func TestRouteReplacing(t *testing.T) {
	d, err := NewDialplan(map[string]Target{"301": {App: ranInfo.ID, Args: []string{"route"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, tc := range []struct {
		id, want string
	}{{"held-call", "held-call"}, {"", "route"}} {
		err := d.Route(context.Background(), &replacingCall{id: tc.id}, "301")
		r, ok := errors.AsType[*ran](err)
		if !ok || len(r.args) != 1 || r.args[0] != tc.want {
			t.Errorf("Replaces %q: %v, want %q", tc.id, err, tc.want)
		}
	}
}

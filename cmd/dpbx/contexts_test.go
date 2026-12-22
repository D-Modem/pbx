package main

import (
	"testing"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/store"
)

// TestDialplanContexts checks that the file routes, the file contexts
// and the store routes go to the right contexts, and that the merge
// does not change the maps of the file.
func TestDialplanContexts(t *testing.T) {
	jail := map[string]core.Target{"_X.": {App: "app.goto", Args: []string{"local"}}}
	cfg := &fileConfig{
		Routes:   map[string]core.Target{"600": {App: "app.echo"}},
		Contexts: map[string]core.Context{"jail": {Routes: jail}, core.ContextLocal: {Include: []string{"jail"}}},
	}
	mergeRoutes(cfg, []store.Route{
		{Direction: store.DirectionIncoming, Pattern: "15552234567", App: "app.echo"},
		{Direction: "jail", Pattern: "0", App: "app.echo"},
	})
	if len(jail) != 1 {
		t.Error("mergeRoutes changed the routes map of the file")
	}
	cs := dialplanContexts(cfg)
	local, incoming := cs[core.ContextLocal], cs[core.ContextIncoming]
	if _, ok := local.Routes["600"]; !ok || len(local.Include) != 1 {
		t.Errorf("local: %+v", local)
	}
	if _, ok := incoming.Routes["15552234567"]; !ok {
		t.Errorf("incoming: %+v", incoming)
	}
	if len(cs["jail"].Routes) != 2 {
		t.Errorf("jail: %+v", cs["jail"])
	}
	if _, err := core.NewDialplanContexts(cs, nil); err != nil {
		t.Error(err)
	}
}

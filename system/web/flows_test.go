package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// flowGraph is a small flow: a menu with one key to a call.
const flowGraph = `{"start":"n1","nodes":[
 {"id":"n1","type":"menu","x":40,"y":40,"text":"Press 1 for sales.","next":{"1":"n2"}},
 {"id":"n2","type":"dial","x":300,"y":40,"target":"sip:201"}]}`

// TestFlowPages saves a flow, renames it and removes it. Each change
// writes the routes of the flow and keeps the other routes.
func TestFlowPages(t *testing.T) {
	srv, s, tenant, reloads := testGUI(t)
	ctx := context.Background()
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	if _, err := s.AddRoute(ctx, tenant, store.Route{Direction: "in", Pattern: "999", App: "app.echo", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	res, err := c.Get(srv.URL + "/flows/new")
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, "flow-editor.js") || !strings.Contains(page, `name="graph"`) {
		t.Error("the editor page has no editor")
	}
	form := url.Values{"csrf": {csrf}, "name": {"main"}, "context": {"in"}, "number": {"15552234567"}, "graph": {flowGraph}, "enabled": {"on"}}
	res, err = c.PostForm(srv.URL+"/flows", form)
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if res.StatusCode != http.StatusSeeOther || *reloads == 0 {
		t.Fatalf("save: %s, reloads %d", res.Status, *reloads)
	}
	routes, _ := s.ListRoutes(ctx, tenant)
	has := func(dir, pattern, app string) bool {
		return slices.ContainsFunc(routes, func(r store.Route) bool { return r.Direction == dir && r.Pattern == pattern && r.App == app })
	}
	if !has("in", "15552234567", "app.goto") || !has("flow-main", "n1", "app.menu") || !has("flow-main--n1", "1", "app.goto") || !has("in", "999", "app.echo") {
		t.Fatalf("routes %+v", routes)
	}

	// Rename the flow: the old routes go away.
	flows, _ := s.ListFlows(ctx, tenant)
	form.Set("name", "sales")
	res, _ = c.PostForm(srv.URL+"/flows/"+itoa(flows[0].ID), form)
	body(t, res)
	routes, _ = s.ListRoutes(ctx, tenant)
	if has("flow-main", "n1", "app.menu") || !has("flow-sales", "n1", "app.menu") || len(routes) != 5 {
		t.Errorf("after the rename: %+v", routes)
	}

	// A bad graph is refused and changes nothing.
	form.Set("graph", `{"start":"n9","nodes":[]}`)
	res, _ = c.PostForm(srv.URL+"/flows/"+itoa(flows[0].ID), form)
	if page := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(page, "no start node") {
		t.Errorf("a bad graph: %s", res.Status)
	}

	res, _ = c.PostForm(srv.URL+"/flows/"+itoa(flows[0].ID)+"/delete", url.Values{"csrf": {csrf}})
	body(t, res)
	routes, _ = s.ListRoutes(ctx, tenant)
	if len(routes) != 1 || !has("in", "999", "app.echo") {
		t.Errorf("after the delete: %+v", routes)
	}
}

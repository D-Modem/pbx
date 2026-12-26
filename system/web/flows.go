package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/D-Modem/pbx/service/flow"
	"github.com/D-Modem/pbx/system/store"
)

// flowRoutes adds the pages of the visual voice menu editor. A flow is
// a resource; each change also writes the routes of the flow.
func (s *Server) flowRoutes() {
	st, tenant := s.deps.Store, s.deps.Tenant
	register(s, resource[store.Flow]{
		path: "flows", listPage: "flows", formPage: "flow", title: "Voice menus",
		list: func(ctx context.Context) ([]store.Flow, error) { return st.ListFlows(ctx, tenant) },
		add: func(ctx context.Context, f store.Flow) (int64, error) {
			id, err := st.AddFlow(ctx, tenant, f)
			if err != nil {
				return 0, err
			}
			return id, s.writeFlow(ctx, "", f)
		},
		update: func(ctx context.Context, f store.Flow) error {
			old, err := st.GetFlow(ctx, tenant, f.ID)
			if err != nil {
				return err
			}
			if err := st.UpdateFlow(ctx, tenant, f); err != nil {
				return err
			}
			return s.writeFlow(ctx, old.Name, f)
		},
		del: func(ctx context.Context, id int64) error {
			f, err := st.GetFlow(ctx, tenant, id)
			if err != nil {
				return err
			}
			if err := st.ReplaceRoutes(ctx, tenant, func(r store.Route) bool { return flow.Owns(f.Name, r) }, nil); err != nil {
				return err
			}
			return st.DeleteFlow(ctx, tenant, id)
		},
		id:    func(f store.Flow) int64 { return f.ID },
		blank: func(*http.Request) store.Flow { return newFlow() },
		parse: parseFlow,
	})
}

// newFlow returns a new flow with one menu.
func newFlow() store.Flow {
	g := flow.Graph{Start: "n1", Nodes: []flow.Node{
		{ID: "n1", Type: flow.TypeMenu, X: 40, Y: 40, Text: "Press 1 for the operator."},
	}}
	b, _ := json.Marshal(g)
	return store.Flow{Direction: store.DirectionIncoming, Graph: string(b), Enabled: true}
}

// writeFlow writes the routes of a flow: it removes the routes of the
// old name and of the name, and adds the routes of the graph. A
// disabled flow has no routes.
//
//   - oldName: the name before the change; empty for a new flow.
func (s *Server) writeFlow(ctx context.Context, oldName string, f store.Flow) error {
	var routes []store.Route
	if f.Enabled {
		g, err := decodeGraph(f.Graph)
		if err != nil {
			return err
		}
		if routes, err = flow.Compile(f.Name, f.Direction, f.Number, g); err != nil {
			return err
		}
	}
	owned := func(r store.Route) bool {
		return flow.Owns(f.Name, r) || (oldName != "" && flow.Owns(oldName, r))
	}
	return s.deps.Store.ReplaceRoutes(ctx, s.deps.Tenant, owned, routes)
}

// decodeGraph reads the JSON of a graph.
func decodeGraph(s string) (flow.Graph, error) {
	var g flow.Graph
	if err := json.Unmarshal([]byte(s), &g); err != nil {
		return g, fmt.Errorf("the flow is not valid JSON: %w", err)
	}
	return g, nil
}

// parseFlow reads the flow form and checks the graph.
func parseFlow(r *http.Request) (store.Flow, error) {
	f := form{r: r}
	fl := store.Flow{
		Name: f.str("name", true), Direction: f.str("context", true), Number: f.str("number", true),
		Graph: r.PostFormValue("graph"), Enabled: f.check("enabled"),
	}
	if f.err != nil {
		return fl, f.err
	}
	if !contextName.MatchString(fl.Direction) {
		return fl, errors.New("a context name has 1 to 64 letters, digits, _ or -")
	}
	g, err := decodeGraph(fl.Graph)
	if err != nil {
		return fl, err
	}
	if _, err := flow.Compile(fl.Name, fl.Direction, fl.Number, g); err != nil {
		return fl, err
	}
	// Keep the graph as the server reads it, with no unknown fields.
	b, _ := json.Marshal(g)
	fl.Graph = string(b)
	return fl, nil
}

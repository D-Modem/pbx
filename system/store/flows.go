package store

import (
	"context"
	"time"
)

// Flow is a call flow of the visual voice menu editor (service/flow).
type Flow struct {
	ID        int64
	Name      string // lower-case letters, digits and single "-"
	Direction string // the context of the entry route, as Route.Direction
	Number    string // the number or pattern that starts the flow
	Graph     string // the nodes, as JSON
	Enabled   bool
	Updated   time.Time
}

// flowSelect reads the columns of scanFlow.
const flowSelect = "SELECT id, name, direction, number, graph, enabled, updated FROM pbx_flows"

// scanFlow reads one row of flowSelect.
func scanFlow(row interface{ Scan(...any) error }) (Flow, error) {
	var f Flow
	err := row.Scan(&f.ID, &f.Name, &f.Direction, &f.Number, &f.Graph, &f.Enabled, &f.Updated)
	return f, err
}

// ListFlows returns the flows of a tenant, in name order.
func (s *Store) ListFlows(ctx context.Context, tenant int64) ([]Flow, error) {
	rows, err := s.Query(ctx, flowSelect+" WHERE tenant_id = ? ORDER BY name", tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Flow
	for rows.Next() {
		f, err := scanFlow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// GetFlow returns one flow of a tenant, or ErrNotFound.
func (s *Store) GetFlow(ctx context.Context, tenant, id int64) (Flow, error) {
	return notFound(scanFlow(s.QueryRow(ctx, flowSelect+" WHERE id = ? AND tenant_id = ?", id, tenant)))
}

// flowCols are the columns that AddFlow and UpdateFlow write.
var flowCols = []string{"name", "direction", "number", "graph", "enabled", "updated"}

// AddFlow adds a flow and returns its id.
//
//   - tenant: the tenant id.
//   - f: the flow; its ID and Updated are not used.
func (s *Store) AddFlow(ctx context.Context, tenant int64, f Flow) (int64, error) {
	return s.Insert(ctx, "pbx_flows", append([]string{"tenant_id"}, flowCols...),
		tenant, f.Name, f.Direction, f.Number, f.Graph, f.Enabled, time.Now().UTC())
}

// UpdateFlow writes all fields of a flow.
//
//   - tenant: the tenant id.
//   - f: the flow, with its ID.
func (s *Store) UpdateFlow(ctx context.Context, tenant int64, f Flow) error {
	return s.update(ctx, "pbx_flows", tenant, f.ID, flowCols, []any{f.Name, f.Direction, f.Number, f.Graph, f.Enabled, time.Now().UTC()})
}

// DeleteFlow removes a flow. Its routes stay: remove them with
// ReplaceRoutes first.
func (s *Store) DeleteFlow(ctx context.Context, tenant, id int64) error {
	return s.delete(ctx, "pbx_flows", tenant, id)
}

// ReplaceRoutes removes the routes of a tenant that owned tells, and
// adds routes, in one transaction. The flow editor uses it to write
// the routes of a flow.
//
//   - tenant: the tenant id.
//   - owned: tells if a route goes away.
//   - add: the new routes; their IDs are not used.
func (s *Store) ReplaceRoutes(ctx context.Context, tenant int64, owned func(Route) bool, add []Route) error {
	all, err := s.routes(ctx, tenant, false)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d := s.Dialect
	for _, r := range all {
		if owned(r) {
			if _, err := tx.ExecContext(ctx, d.Rebind("DELETE FROM pbx_routes WHERE id = ? AND tenant_id = ?"), r.ID, tenant); err != nil {
				return err
			}
		}
	}
	q := "INSERT INTO pbx_routes (tenant_id, direction, pattern, priority, target, enabled) VALUES (?, ?, ?, ?, ?, ?)"
	for _, r := range add {
		args, err := routeArgs(r)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, d.Rebind(q), append([]any{tenant}, args...)...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

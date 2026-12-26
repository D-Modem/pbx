package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ErrNotFound tells that no row of the tenant has the id.
var ErrNotFound = errors.New("store: not found")

// The columns that AddExtension and UpdateExtension write, in the order
// of extensionArgs.
var extensionCols = []string{"number", "name", "sip_user", "sip_secret", "profile", "modem_safe", "pin", "totp_secret", "directory_user", "external_id", "enabled"}

// extensionArgs returns the values of extensionCols. An empty PIN or
// secret is NULL.
func extensionArgs(e Extension) []any {
	return []any{e.Number, e.Name, e.SIPUser, e.SIPSecret, e.Profile, e.ModemSafe, nullString(e.PIN), nullString(e.TOTP),
		nullString(e.DirectoryUser), nullString(e.ExternalID), e.Enabled}
}

// The columns that AddTrunk and UpdateTrunk write, in the order of
// trunkArgs.
var trunkCols = []string{"name", "host", "transport", "proxy", "username", "auth_user", "secret",
	"from_user", "from_domain", "register", "expires", "codecs", "match_from", "allow_prefixes", "deny_prefixes",
	"max_calls", "max_calls_hour", "max_spend_day", "context", "gin", "modem_safe", "enabled",
	"provider", "contact_host", "keepalive"}

// trunkArgs returns the values of trunkCols. An empty optional field is
// NULL.
func trunkArgs(t Trunk) []any {
	return []any{t.Name, t.Host, nullString(t.Transport), nullString(t.Proxy), nullString(t.User),
		nullString(t.AuthUser), nullString(t.Password), nullString(t.FromUser), nullString(t.FromDomain),
		t.Register, t.Expires, strings.Join(t.Codecs, ","), nullString(strings.Join(t.Match, ",")),
		nullString(strings.Join(t.Allow, ",")), nullString(strings.Join(t.Deny, ",")),
		t.MaxCalls, t.MaxCallsHour, t.MaxSpendDay, nullString(t.Context), t.GIN, t.ModemSafe, t.Enabled,
		nullString(t.Provider), nullString(t.ContactHost), nullInt(t.Keepalive)}
}

// The columns that AddRoute and UpdateRoute write, in the order of
// routeArgs.
var routeCols = []string{"direction", "pattern", "priority", "target", "enabled"}

// routeArgs returns the values of routeCols. The target is a JSON array
// of the app and its arguments.
func routeArgs(r Route) ([]any, error) {
	target, err := json.Marshal(append([]string{r.App}, r.Args...))
	if err != nil {
		return nil, err
	}
	return []any{r.Direction, r.Pattern, r.Priority, string(target), r.Enabled}, nil
}

// ListExtensions returns all extensions of a tenant, the disabled ones
// too, in number order.
func (s *Store) ListExtensions(ctx context.Context, tenant int64) ([]Extension, error) {
	return s.extensions(ctx, tenant, false)
}

// ListTrunks returns all trunks of a tenant, the disabled ones too, in
// name order.
func (s *Store) ListTrunks(ctx context.Context, tenant int64) ([]Trunk, error) {
	return s.trunks(ctx, tenant, false)
}

// ListRoutes returns all routes of a tenant, the disabled ones too, in
// priority order.
func (s *Store) ListRoutes(ctx context.Context, tenant int64) ([]Route, error) {
	return s.routes(ctx, tenant, false)
}

// AddExtension adds an extension and returns its id.
//
//   - tenant: the tenant id.
//   - e: the extension; its ID is not used.
func (s *Store) AddExtension(ctx context.Context, tenant int64, e Extension) (int64, error) {
	cols := append([]string{"tenant_id", "created"}, extensionCols...)
	return s.Insert(ctx, "pbx_extensions", cols, append([]any{tenant, time.Now().UTC()}, extensionArgs(e)...)...)
}

// AddTrunk adds a trunk and returns its id.
//
//   - tenant: the tenant id.
//   - t: the trunk; its ID is not used.
func (s *Store) AddTrunk(ctx context.Context, tenant int64, t Trunk) (int64, error) {
	return s.Insert(ctx, "pbx_trunks", append([]string{"tenant_id"}, trunkCols...), append([]any{tenant}, trunkArgs(t)...)...)
}

// AddRoute adds a route and returns its id.
//
//   - tenant: the tenant id.
//   - r: the route; its ID is not used.
func (s *Store) AddRoute(ctx context.Context, tenant int64, r Route) (int64, error) {
	args, err := routeArgs(r)
	if err != nil {
		return 0, err
	}
	return s.Insert(ctx, "pbx_routes", append([]string{"tenant_id"}, routeCols...), append([]any{tenant}, args...)...)
}

// UpdateExtension writes all fields of an extension.
//
//   - tenant: the tenant id.
//   - e: the extension, with its ID.
func (s *Store) UpdateExtension(ctx context.Context, tenant int64, e Extension) error {
	return s.update(ctx, "pbx_extensions", tenant, e.ID, extensionCols, extensionArgs(e))
}

// UpdateTrunk writes all fields of a trunk.
//
//   - tenant: the tenant id.
//   - t: the trunk, with its ID.
func (s *Store) UpdateTrunk(ctx context.Context, tenant int64, t Trunk) error {
	return s.update(ctx, "pbx_trunks", tenant, t.ID, trunkCols, trunkArgs(t))
}

// UpdateRoute writes all fields of a route.
//
//   - tenant: the tenant id.
//   - r: the route, with its ID.
func (s *Store) UpdateRoute(ctx context.Context, tenant int64, r Route) error {
	args, err := routeArgs(r)
	if err != nil {
		return err
	}
	return s.update(ctx, "pbx_routes", tenant, r.ID, routeCols, args)
}

// DeleteExtension removes an extension.
func (s *Store) DeleteExtension(ctx context.Context, tenant, id int64) error {
	return s.delete(ctx, "pbx_extensions", tenant, id)
}

// DeleteTrunk removes a trunk. The call records of the trunk keep it:
// the database refuses to remove a trunk that has call records. Disable
// it instead.
func (s *Store) DeleteTrunk(ctx context.Context, tenant, id int64) error {
	return s.delete(ctx, "pbx_trunks", tenant, id)
}

// DeleteRoute removes a route.
func (s *Store) DeleteRoute(ctx context.Context, tenant, id int64) error {
	return s.delete(ctx, "pbx_routes", tenant, id)
}

// update sets columns of one row of a tenant.
//
//   - table, cols: names from code.
//   - id: the row id.
//   - args: one value for each column.
func (s *Store) update(ctx context.Context, table string, tenant, id int64, cols []string, args []any) error {
	d := s.Dialect
	set := make([]string, len(cols))
	for i, c := range cols {
		set[i] = d.Quote(c) + " = ?"
	}
	q := "UPDATE " + d.Quote(table) + " SET " + strings.Join(set, ", ") + " WHERE id = ? AND tenant_id = ?"
	res, err := s.Exec(ctx, q, append(args, id, tenant)...)
	return oneRow(res, err)
}

// delete removes one row of a tenant.
//
//   - table: a name from code.
//   - id: the row id.
func (s *Store) delete(ctx context.Context, table string, tenant, id int64) error {
	res, err := s.Exec(ctx, "DELETE FROM "+s.Dialect.Quote(table)+" WHERE id = ? AND tenant_id = ?", id, tenant)
	return oneRow(res, err)
}

// oneRow returns ErrNotFound if a statement changed no row.
func oneRow(res interface{ RowsAffected() (int64, error) }, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

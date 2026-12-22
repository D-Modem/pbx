package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Extension is a row of pbx_extensions: a phone line or an ATA port.
type Extension struct {
	ID        int64
	Number    string // the number that other users dial
	Name      string // the name for the caller ID and the GUI
	SIPUser   string // the SIP user name of the device
	SIPSecret string // the SIP password of the device
	Profile   string // the device profile, for example "cisco-vg204"
	ModemSafe bool   // the line passed the line probe
	Enabled   bool
}

// Trunk is a row of pbx_trunks. Its fields are the fields of the trunk
// configuration of channel.sip.
type Trunk struct {
	ID           int64
	Name         string
	Host         string
	Transport    string
	Proxy        string
	User         string // the column "username"
	AuthUser     string
	Password     string // the column "secret"
	FromUser     string
	FromDomain   string
	Register     bool
	Expires      int
	Codecs       []string
	Match        []string // the column "match_from"
	Allow        []string // the column "allow_prefixes"
	Deny         []string // the column "deny_prefixes"
	MaxCalls     int
	MaxCallsHour int
	MaxSpendDay  int64
	ModemSafe    bool
	Enabled      bool
}

// The directions of a route.
const (
	DirectionLocal    = "out" // calls from authenticated users
	DirectionIncoming = "in"  // calls from trunks and trusted addresses
)

// Route is a row of pbx_routes.
type Route struct {
	ID        int64
	Direction string // DirectionLocal or DirectionIncoming
	Pattern   string // a number, or a pattern that starts with "_"
	Priority  int    // of two routes with the same pattern, the lower number wins
	App       string // the module ID of the app
	Args      []string
	Enabled   bool
}

// Config is the call configuration of one tenant.
type Config struct {
	Extensions []Extension
	Trunks     []Trunk
	Routes     []Route
}

// Tenant returns the id of a tenant.
//
//   - name: the tenant name.
//   - create: make the tenant if it does not exist.
func (s *Store) Tenant(ctx context.Context, name string, create bool) (int64, error) {
	var id int64
	err := s.QueryRow(ctx, "SELECT id FROM pbx_tenants WHERE name = ?", name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) && create {
		return s.Insert(ctx, "pbx_tenants", []string{"name", "created"}, name, time.Now().UTC())
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: no tenant %q", name)
	}
	return id, err
}

// LoadConfig reads the enabled extensions, trunks and routes of a
// tenant.
//
//   - tenant: the tenant id.
func (s *Store) LoadConfig(ctx context.Context, tenant int64) (*Config, error) {
	var cfg Config
	var err error
	if cfg.Extensions, err = s.extensions(ctx, tenant); err != nil {
		return nil, fmt.Errorf("store: extensions: %w", err)
	}
	if cfg.Trunks, err = s.trunks(ctx, tenant); err != nil {
		return nil, fmt.Errorf("store: trunks: %w", err)
	}
	if cfg.Routes, err = s.routes(ctx, tenant); err != nil {
		return nil, fmt.Errorf("store: routes: %w", err)
	}
	return &cfg, nil
}

// extensions reads the enabled extensions of a tenant.
func (s *Store) extensions(ctx context.Context, tenant int64) ([]Extension, error) {
	rows, err := s.Query(ctx, `SELECT id, number, name, sip_user, sip_secret, profile, modem_safe
		FROM pbx_extensions WHERE tenant_id = ? AND enabled = ? ORDER BY number`, tenant, true)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Extension
	for rows.Next() {
		e := Extension{Enabled: true}
		if err := rows.Scan(&e.ID, &e.Number, &e.Name, &e.SIPUser, &e.SIPSecret, &e.Profile, &e.ModemSafe); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// trunks reads the enabled trunks of a tenant.
func (s *Store) trunks(ctx context.Context, tenant int64) ([]Trunk, error) {
	rows, err := s.Query(ctx, `SELECT id, name, host, transport, proxy, username, auth_user, secret,
		from_user, from_domain, register, expires, codecs, match_from, allow_prefixes, deny_prefixes,
		max_calls, max_calls_hour, max_spend_day, modem_safe
		FROM pbx_trunks WHERE tenant_id = ? AND enabled = ? ORDER BY name`, tenant, true)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trunk
	for rows.Next() {
		t := Trunk{Enabled: true}
		// The columns of migration 2, and username and secret, can be
		// NULL.
		var transport, proxy, user, authUser, secret, fromUser, fromDomain, match, allow, deny sql.NullString
		var register sql.NullBool
		var expires sql.NullInt64
		var codecs string
		if err := rows.Scan(&t.ID, &t.Name, &t.Host, &transport, &proxy, &user, &authUser, &secret,
			&fromUser, &fromDomain, &register, &expires, &codecs, &match, &allow, &deny,
			&t.MaxCalls, &t.MaxCallsHour, &t.MaxSpendDay, &t.ModemSafe); err != nil {
			return nil, err
		}
		t.Transport, t.Proxy, t.User, t.AuthUser = transport.String, proxy.String, user.String, authUser.String
		t.Password, t.FromUser, t.FromDomain = secret.String, fromUser.String, fromDomain.String
		t.Register, t.Expires = register.Bool, int(expires.Int64)
		t.Codecs, t.Match = splitList(codecs), splitList(match.String)
		t.Allow, t.Deny = splitList(allow.String), splitList(deny.String)
		out = append(out, t)
	}
	return out, rows.Err()
}

// routes reads the enabled routes of a tenant. Of two routes with the
// same direction and pattern, only the one with the lowest priority is
// in the result.
func (s *Store) routes(ctx context.Context, tenant int64) ([]Route, error) {
	rows, err := s.Query(ctx, `SELECT id, direction, pattern, priority, target
		FROM pbx_routes WHERE tenant_id = ? AND enabled = ? ORDER BY priority, id`, tenant, true)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Route
	seen := make(map[[2]string]bool)
	for rows.Next() {
		r := Route{Enabled: true}
		var target string
		if err := rows.Scan(&r.ID, &r.Direction, &r.Pattern, &r.Priority, &target); err != nil {
			return nil, err
		}
		if r.App, r.Args, err = parseTarget(target); err != nil {
			return nil, fmt.Errorf("route %d: %w", r.ID, err)
		}
		key := [2]string{r.Direction, r.Pattern}
		if !seen[key] {
			seen[key] = true
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// AddExtension adds an extension and returns its id.
//
//   - tenant: the tenant id.
//   - e: the extension; its ID is not used.
func (s *Store) AddExtension(ctx context.Context, tenant int64, e Extension) (int64, error) {
	return s.Insert(ctx, "pbx_extensions",
		[]string{"tenant_id", "number", "name", "sip_user", "sip_secret", "profile", "modem_safe", "enabled", "created"},
		tenant, e.Number, e.Name, e.SIPUser, e.SIPSecret, e.Profile, e.ModemSafe, e.Enabled, time.Now().UTC())
}

// AddTrunk adds a trunk and returns its id.
//
//   - tenant: the tenant id.
//   - t: the trunk; its ID is not used.
func (s *Store) AddTrunk(ctx context.Context, tenant int64, t Trunk) (int64, error) {
	return s.Insert(ctx, "pbx_trunks",
		[]string{"tenant_id", "name", "host", "transport", "proxy", "username", "auth_user", "secret",
			"from_user", "from_domain", "register", "expires", "codecs", "match_from", "allow_prefixes", "deny_prefixes",
			"max_calls", "max_calls_hour", "max_spend_day", "modem_safe", "enabled"},
		tenant, t.Name, t.Host, nullString(t.Transport), nullString(t.Proxy), nullString(t.User),
		nullString(t.AuthUser), nullString(t.Password), nullString(t.FromUser), nullString(t.FromDomain),
		t.Register, t.Expires, strings.Join(t.Codecs, ","), nullString(strings.Join(t.Match, ",")),
		nullString(strings.Join(t.Allow, ",")), nullString(strings.Join(t.Deny, ",")),
		t.MaxCalls, t.MaxCallsHour, t.MaxSpendDay, t.ModemSafe, t.Enabled)
}

// AddRoute adds a route and returns its id.
//
//   - tenant: the tenant id.
//   - r: the route; its ID is not used.
func (s *Store) AddRoute(ctx context.Context, tenant int64, r Route) (int64, error) {
	target, err := json.Marshal(append([]string{r.App}, r.Args...))
	if err != nil {
		return 0, err
	}
	return s.Insert(ctx, "pbx_routes",
		[]string{"tenant_id", "direction", "pattern", "priority", "target", "enabled"},
		tenant, r.Direction, r.Pattern, r.Priority, string(target), r.Enabled)
}

// parseTarget reads the target column of a route: a JSON array of the
// app and its arguments, for example ["app.dial","sip:${EXTEN}","30"],
// or the app and its arguments separated by spaces.
func parseTarget(s string) (string, []string, error) {
	var parts []string
	if strings.HasPrefix(strings.TrimSpace(s), "[") {
		if err := json.Unmarshal([]byte(s), &parts); err != nil {
			return "", nil, fmt.Errorf("target: %w", err)
		}
	} else {
		parts = strings.Fields(s)
	}
	if len(parts) == 0 || parts[0] == "" {
		return "", nil, errors.New("target: no app")
	}
	return parts[0], parts[1:], nil
}

// splitList splits a comma-separated column. An empty string gives nil.
func splitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// nullString returns NULL for an empty string.
func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

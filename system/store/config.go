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
	PIN       string // a fixed PIN to log in with app.auth; empty for none
	TOTP      string // the base32 secret of a time-based PIN (package otp); empty for none
	// DirectoryUser is the user at the identity provider, for single
	// sign-on to the user portal and for SCIM; empty for none.
	DirectoryUser string
	ExternalID    string // the ID of the user in the directory (SCIM); empty for none
	Enabled       bool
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
	Context      string // the dialplan context of incoming calls; empty for "incoming"
	GIN          bool   // register all numbers with one REGISTER (RFC 6140)
	Provider     string // the preset of service/sipprov; it gives the settings that the trunk does not set
	ContactHost  string // the DNS name of D-PBX for Contact and From (Microsoft Teams, Zoom)
	Keepalive    int    // seconds between keepalive OPTIONS; 0: the setting of the preset
	ModemSafe    bool
	Enabled      bool
}

// The directions of a route.
const (
	DirectionLocal    = "out" // calls from authenticated users
	DirectionIncoming = "in"  // calls from trunks and trusted addresses
)

// RouteContext returns the dialplan context of a route direction:
// "local" for DirectionLocal, "incoming" for DirectionIncoming, and
// any other direction is the name of the context.
func RouteContext(direction string) string {
	switch direction {
	case DirectionLocal:
		return "local"
	case DirectionIncoming:
		return "incoming"
	}
	return direction
}

// RouteDirection is the inverse of RouteContext.
func RouteDirection(context string) string {
	switch context {
	case "local":
		return DirectionLocal
	case "incoming":
		return DirectionIncoming
	}
	return context
}

// Route is a row of pbx_routes.
type Route struct {
	ID        int64
	Direction string // DirectionLocal, DirectionIncoming, or the name of another context (RouteContext)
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
	if cfg.Extensions, err = s.extensions(ctx, tenant, true); err != nil {
		return nil, fmt.Errorf("store: extensions: %w", err)
	}
	if cfg.Trunks, err = s.trunks(ctx, tenant, true); err != nil {
		return nil, fmt.Errorf("store: trunks: %w", err)
	}
	if cfg.Routes, err = s.routes(ctx, tenant, true); err != nil {
		return nil, fmt.Errorf("store: routes: %w", err)
	}
	return &cfg, nil
}

// where returns the WHERE clause and arguments for the rows of a
// tenant, and only the enabled rows if enabledOnly.
func where(tenant int64, enabledOnly bool) (string, []any) {
	if enabledOnly {
		return " WHERE tenant_id = ? AND enabled = ?", []any{tenant, true}
	}
	return " WHERE tenant_id = ?", []any{tenant}
}

// extensions reads the extensions of a tenant.
//
//   - enabledOnly: leave out the disabled extensions.
func (s *Store) extensions(ctx context.Context, tenant int64, enabledOnly bool) ([]Extension, error) {
	w, args := where(tenant, enabledOnly)
	rows, err := s.Query(ctx, `SELECT id, number, name, sip_user, sip_secret, profile, modem_safe, pin, totp_secret, directory_user, external_id, enabled
		FROM pbx_extensions`+w+` ORDER BY number`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Extension
	for rows.Next() {
		var e Extension
		var pin, totp, dirUser, extID sql.NullString // the columns of migrations 3 and 16 can be NULL
		if err := rows.Scan(&e.ID, &e.Number, &e.Name, &e.SIPUser, &e.SIPSecret, &e.Profile, &e.ModemSafe, &pin, &totp,
			&dirUser, &extID, &e.Enabled); err != nil {
			return nil, err
		}
		e.PIN, e.TOTP, e.DirectoryUser, e.ExternalID = pin.String, totp.String, dirUser.String, extID.String
		out = append(out, e)
	}
	return out, rows.Err()
}

// trunks reads the trunks of a tenant.
//
//   - enabledOnly: leave out the disabled trunks.
func (s *Store) trunks(ctx context.Context, tenant int64, enabledOnly bool) ([]Trunk, error) {
	w, args := where(tenant, enabledOnly)
	rows, err := s.Query(ctx, `SELECT id, name, host, transport, proxy, username, auth_user, secret,
		from_user, from_domain, register, expires, codecs, match_from, allow_prefixes, deny_prefixes,
		max_calls, max_calls_hour, max_spend_day, context, gin, modem_safe, enabled,
		provider, contact_host, keepalive
		FROM pbx_trunks`+w+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trunk
	for rows.Next() {
		var t Trunk
		// The columns of migrations 2, 3, 15 and 18, and username and
		// secret, can be NULL.
		var transport, proxy, user, authUser, secret, fromUser, fromDomain, match, allow, deny, dialCtx sql.NullString
		var provider, contactHost sql.NullString
		var keepalive sql.NullInt64
		var register, gin sql.NullBool
		var expires sql.NullInt64
		var codecs string
		if err := rows.Scan(&t.ID, &t.Name, &t.Host, &transport, &proxy, &user, &authUser, &secret,
			&fromUser, &fromDomain, &register, &expires, &codecs, &match, &allow, &deny,
			&t.MaxCalls, &t.MaxCallsHour, &t.MaxSpendDay, &dialCtx, &gin, &t.ModemSafe, &t.Enabled,
			&provider, &contactHost, &keepalive); err != nil {
			return nil, err
		}
		t.Transport, t.Proxy, t.User, t.AuthUser = transport.String, proxy.String, user.String, authUser.String
		t.Password, t.FromUser, t.FromDomain = secret.String, fromUser.String, fromDomain.String
		t.Register, t.Expires = register.Bool, int(expires.Int64)
		t.Codecs, t.Match = splitList(codecs), splitList(match.String)
		t.Allow, t.Deny = splitList(allow.String), splitList(deny.String)
		t.Context, t.GIN = dialCtx.String, gin.Bool
		t.Provider, t.ContactHost, t.Keepalive = provider.String, contactHost.String, int(keepalive.Int64)
		out = append(out, t)
	}
	return out, rows.Err()
}

// routes reads the routes of a tenant.
//
//   - active: only the routes that calls use: the enabled ones, and of
//     two routes with the same direction and pattern only the one with
//     the lowest priority. Otherwise all routes, in priority order.
func (s *Store) routes(ctx context.Context, tenant int64, active bool) ([]Route, error) {
	w, args := where(tenant, active)
	rows, err := s.Query(ctx, `SELECT id, direction, pattern, priority, target, enabled
		FROM pbx_routes`+w+` ORDER BY priority, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Route
	seen := make(map[[2]string]bool)
	for rows.Next() {
		var r Route
		var target string
		if err := rows.Scan(&r.ID, &r.Direction, &r.Pattern, &r.Priority, &target, &r.Enabled); err != nil {
			return nil, err
		}
		if r.App, r.Args, err = parseTarget(target); err != nil {
			return nil, fmt.Errorf("route %d: %w", r.ID, err)
		}
		key := [2]string{r.Direction, r.Pattern}
		if !active || !seen[key] {
			seen[key] = true
			out = append(out, r)
		}
	}
	return out, rows.Err()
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

// nullInt returns NULL for 0.
func nullInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

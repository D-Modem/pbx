package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/system/store"
)

// storeConfig is the "store" object of the configuration file: the
// database that holds the users, trunks and routes.
type storeConfig struct {
	Database string `json:"database"` // sqlite, mysql, mariadb, postgres or sqlserver
	DSN      string `json:"dsn"`      // the data source name, in the format of the driver
	Tenant   string `json:"tenant"`   // the tenant to load; default "default"
}

// loadStore opens the database, applies the migrations and adds the
// configuration of the tenant to cfg. An entry in the database replaces
// an entry in the file with the same name, user or pattern.
//
//   - cfg: the configuration from the file. loadStore changes it.
func loadStore(ctx context.Context, cfg *fileConfig) (int, error) {
	sc := cfg.Store
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	s, err := store.Open(ctx, sc.Database, sc.DSN)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		return 0, err
	}
	tenant, err := s.Tenant(ctx, tenantName(sc), true)
	if err != nil {
		return 0, err
	}
	db, err := s.LoadConfig(ctx, tenant)
	if err != nil {
		return 0, err
	}
	if err := mergeSIP(cfg, db); err != nil {
		return 0, err
	}
	mergeRoutes(cfg, db.Routes)
	mergeLogins(cfg, db.Extensions)
	cfg.storeContacts = storeContacts(db.Extensions)
	return len(db.Extensions) + len(db.Trunks) + len(db.Routes), nil
}

// mergeSIP adds the extensions and trunks of the database to the SIP
// configuration of the file.
//
//   - cfg: the configuration from the file. Its SIP field changes.
//   - db: the configuration from the database.
func mergeSIP(cfg *fileConfig, db *store.Config) error {
	var sc sip.Config
	if len(cfg.SIP) > 0 {
		dec := json.NewDecoder(bytes.NewReader(cfg.SIP))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&sc); err != nil {
			return fmt.Errorf("sip: %w", err)
		}
	}
	if sc.Users == nil {
		sc.Users = make(map[string]string)
	}
	for _, e := range db.Extensions {
		sc.Users[e.SIPUser] = e.SIPSecret
	}
	if sc.Trunks == nil {
		sc.Trunks = make(map[string]sip.TrunkConfig)
	}
	for _, t := range db.Trunks {
		sc.Trunks[t.Name] = sip.TrunkConfig{
			Host: t.Host, Transport: t.Transport, Proxy: t.Proxy,
			User: t.User, AuthUser: t.AuthUser, Password: t.Password,
			FromUser: t.FromUser, FromDomain: t.FromDomain,
			Register: t.Register, Expires: t.Expires,
			Codecs: t.Codecs, Match: t.Match, Allow: t.Allow, Deny: t.Deny,
			MaxCalls: t.MaxCalls, MaxCallsHour: t.MaxCallsHour, MaxSpendDay: t.MaxSpendDay,
			Context: t.Context, GIN: t.GIN,
			Provider: t.Provider, ContactHost: t.ContactHost, Keepalive: t.Keepalive,
		}
	}
	raw, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	cfg.SIP = raw
	return nil
}

// mergeRoutes adds the routes of the database to the routes of the
// file: DirectionLocal to Routes, DirectionIncoming to Incoming, and a
// route of another context to that context in Contexts.
//
//   - cfg: the configuration from the file. Its route maps change.
//   - routes: the routes from the database.
func mergeRoutes(cfg *fileConfig, routes []store.Route) {
	for _, r := range routes {
		t := core.Target{App: r.App, Args: r.Args}
		var m *map[string]core.Target
		switch r.Direction {
		case store.DirectionLocal:
			m = &cfg.Routes
		case store.DirectionIncoming:
			m = &cfg.Incoming
		default:
			if cfg.Contexts == nil {
				cfg.Contexts = make(map[string]core.Context)
			}
			c := cfg.Contexts[r.Direction]
			c.Routes = maps.Clone(c.Routes) // the map can be shared with the file
			if c.Routes == nil {
				c.Routes = make(map[string]core.Target)
			}
			c.Routes[r.Pattern] = t
			cfg.Contexts[r.Direction] = c
			continue
		}
		if *m == nil {
			*m = make(map[string]core.Target)
		}
		(*m)[r.Pattern] = t
	}
}

// mergeLogins adds the PINs of the extensions to the logins of the
// file, by extension number. An extension with no PIN and no secret
// adds nothing.
//
//   - cfg: the configuration from the file. Its Logins map changes.
//   - exts: the extensions from the database.
func mergeLogins(cfg *fileConfig, exts []store.Extension) {
	for _, e := range exts {
		if e.PIN == "" && e.TOTP == "" {
			continue
		}
		if cfg.Logins == nil {
			cfg.Logins = make(map[string]module.Credentials)
		}
		cfg.Logins[e.Number] = module.Credentials{PIN: e.PIN, TOTP: e.TOTP}
	}
}

// storeContacts returns the enabled extensions with a name, as
// contacts of the phonebook.
func storeContacts(exts []store.Extension) []module.Contact {
	var out []module.Contact
	for _, e := range exts {
		if e.Enabled && strings.TrimSpace(e.Name) != "" && e.Number != "" {
			out = append(out, module.Contact{Name: e.Name, Number: e.Number})
		}
	}
	return out
}

// tenantName returns the tenant of a store configuration, or
// "default".
func tenantName(sc *storeConfig) string {
	if sc.Tenant == "" {
		return "default"
	}
	return sc.Tenant
}

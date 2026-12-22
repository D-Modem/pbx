package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/D-Modem/pbx/clients"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/store"
)

// The apps find the client of a caller ID through the switch.
var _ module.Clients = (*clients.Directory)(nil)

// openClients opens the database of the configuration and the client
// directory (the users of the BBS). It does not apply the migrations:
// the server does that.
//
//   - sc: the "store" object; nil is an error.
func openClients(ctx context.Context, sc *storeConfig) (*clients.Directory, *store.Store, error) {
	if sc == nil {
		return nil, nil, errors.New(`clients: the configuration has no "store" object`)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	st, err := store.Open(ctx, sc.Database, sc.DSN)
	if err != nil {
		return nil, nil, err
	}
	tenant, err := st.Tenant(ctx, tenantName(sc), false)
	if err == nil {
		var d *clients.Directory
		if d, err = clients.Open(ctx, st, tenant); err == nil {
			return d, st, nil
		}
	}
	st.Close()
	return nil, nil, err
}

// dirClients is the client directory of "dpbx -ppp" (pppClients).
type dirClients struct {
	ctx    context.Context
	d      *clients.Directory
	st     *store.Store
	log    *slog.Logger
	limits *clients.Limits // nil for no limits

	mu    sync.Mutex
	allow map[string]clients.Allowance // by the user that Check accepted
}

// openPPPClients opens the client directory for "dpbx -ppp" with the
// "clients" setting. Close it after the call.
//
//   - sc: the "store" object.
//   - limits: the limits of the clients; nil for none.
//   - log: the logger; the errors of the database go to it.
func openPPPClients(ctx context.Context, sc *storeConfig, limits *clients.Limits, log *slog.Logger) (*dirClients, error) {
	d, st, err := openClients(ctx, sc)
	if err != nil {
		return nil, err
	}
	return &dirClients{ctx: ctx, d: d, st: st, log: log, limits: limits, allow: map[string]clients.Allowance{}}, nil
}

// Check checks the PAP password of a client. A wrong password is
// false; an error of the database is false and goes to the log.
//
// A client who used all of a limit cannot log in.
func (c *dirClients) Check(user, password string) bool {
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	cl, err := c.d.Check(ctx, user, password)
	if err != nil {
		if !errors.Is(err, clients.ErrLogin) {
			c.log.Error("ppp: client directory", "user", user, "err", err)
		}
		return false
	}
	a, err := c.d.Allowance(ctx, cl.Name, c.limits.For(cl), time.Now())
	if err != nil {
		if errors.Is(err, clients.ErrLimit) {
			c.log.Info("ppp: the client cannot log in", "user", cl.Name, "reason", err)
		} else {
			c.log.Error("ppp: usage history", "user", cl.Name, "err", err)
		}
		return false
	}
	c.mu.Lock()
	c.allow[user] = a
	c.mu.Unlock()
	return true
}

// Allowance returns what a client that Check accepted can use in the
// session.
//
//   - user: the PAP user name.
func (c *dirClients) Allowance(user string) clients.Allowance {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allow[user]
}

// Record keeps a session in the usage history. An error goes to the
// log: the session ended already.
func (c *dirClients) Record(s clients.Session) {
	// The call context can be done (the caller hung up): the record
	// gets its own time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), 10*time.Second)
	defer cancel()
	if err := c.d.AddSession(ctx, s); err != nil {
		c.log.Error("ppp: usage history", "user", s.Client, "err", err)
	}
}

// Close closes the database.
func (c *dirClients) Close() error { return c.st.Close() }

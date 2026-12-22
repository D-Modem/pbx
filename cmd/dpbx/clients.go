package main

import (
	"context"
	"errors"
	"log/slog"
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

// clientCheck returns the PAP check of "dpbx -ppp" with the "clients"
// setting, and the function that closes the database.
//
//   - sc: the "store" object.
//   - log: the logger; a failed check is logged with its reason.
func clientCheck(ctx context.Context, sc *storeConfig, log *slog.Logger) (func(user, password string) bool, func(), error) {
	d, st, err := openClients(ctx, sc)
	if err != nil {
		return nil, nil, err
	}
	check := func(user, password string) bool {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, err := d.Check(ctx, user, password)
		if err != nil && !errors.Is(err, clients.ErrLogin) {
			log.Error("ppp: client directory", "user", user, "err", err)
		}
		return err == nil
	}
	return check, func() { st.Close() }, nil
}

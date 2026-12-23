package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/D-Modem/pbx/service/provision"
	"github.com/D-Modem/pbx/system/store"
)

// startProvision opens the store and starts the provisioning server. It
// returns the server, for the devices pages of the GUI, and a function
// that stops the server and closes the store.
//
//   - cfg: the configuration; Provision and Store must be set.
//   - log: the root logger.
func startProvision(ctx context.Context, cfg *fileConfig, log *slog.Logger) (*provision.Service, func() error, error) {
	if cfg.Store == nil {
		return nil, nil, errors.New(`provision: the "provision" object needs a "store"`)
	}
	s, err := store.Open(ctx, cfg.Store.Database, cfg.Store.DSN)
	if err != nil {
		return nil, nil, err
	}
	svc, err := provision.Start(ctx, *cfg.Provision, cfg.Networks, s, log)
	if err != nil {
		return nil, nil, errors.Join(err, s.Close())
	}
	return svc, func() error { return errors.Join(svc.Close(), s.Close()) }, nil
}

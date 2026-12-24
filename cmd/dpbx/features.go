package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/features"
	"github.com/D-Modem/pbx/system/store"
)

// featuresVersion is the migration that makes the table pbx_features.
const featuresVersion = 7

// openFeatures returns where D-PBX keeps the settings that users set
// with feature codes (do not disturb and call forwarding). With a
// store at migration 7 or later, the settings are in the database.
// Otherwise they are in memory, and go away when D-PBX stops.
//
//   - sc: the "store" object; nil for none.
//
// It returns the settings and a function that closes the database.
func openFeatures(ctx context.Context, sc *storeConfig, log *slog.Logger) (module.Features, func() error, error) {
	none := func() error { return nil }
	if sc == nil {
		return new(features.Memory), none, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	st, err := store.Open(ctx, sc.Database, sc.DSN)
	if err != nil {
		return nil, none, err
	}
	v, err := st.Version(ctx)
	if err != nil {
		return nil, none, errors.Join(err, st.Close())
	}
	if v < featuresVersion {
		log.Warn("dpbx: the database has no table for user features; they stay in memory. Run dpbx -migrate.", "version", v)
		return new(features.Memory), none, st.Close()
	}
	tenant, err := st.Tenant(ctx, tenantName(sc), true)
	if err != nil {
		return nil, none, errors.Join(err, st.Close())
	}
	return features.NewStore(st, tenant, v), st.Close, nil
}

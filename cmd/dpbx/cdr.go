package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/service/cdr"
	"github.com/D-Modem/pbx/system/store"
)

// openCDR starts the writer of the call records of the "cdr" object.
//
// It returns nil if the configuration has no "cdr" object.
func openCDR(ctx context.Context, cfg *fileConfig, log *slog.Logger) (*cdr.Writer, error) {
	c := cfg.CDR
	if c == nil {
		return nil, nil
	}
	var sinks []cdr.Sink
	closeAll := func(err error) (*cdr.Writer, error) {
		for _, s := range sinks {
			err = errors.Join(err, s.Close())
		}
		return nil, err
	}
	if c.CSV != "" {
		s, err := cdr.OpenCSV(c.CSV)
		if err != nil {
			return nil, err
		}
		sinks = append(sinks, s)
	}
	if c.Database {
		s, err := openCDRStore(ctx, cfg.Store)
		if err != nil {
			return closeAll(err)
		}
		sinks = append(sinks, s)
		if c.QueueReport != nil {
			if err := s.StartQueueReports(*c.QueueReport, log); err != nil {
				return closeAll(err)
			}
		}
	} else if c.QueueReport != nil {
		return closeAll(errors.New(`cdr: "queue_report" needs "database"`))
	}
	if len(sinks) == 0 {
		return nil, errors.New(`cdr: set "csv" or "database"`)
	}
	return cdr.New(log, c.Queue, sinks...), nil
}

// openCDRStore opens the database for the call records. The database
// must be at migration cdr.Version or later.
func openCDRStore(ctx context.Context, sc *storeConfig) (*cdr.StoreSink, error) {
	if sc == nil {
		return nil, errors.New(`cdr: "database" needs a "store"`)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	st, err := store.Open(ctx, sc.Database, sc.DSN)
	if err != nil {
		return nil, err
	}
	v, err := st.Version(ctx)
	if err == nil && v < cdr.Version {
		err = errors.New("cdr: the database has no call record columns; run dpbx -migrate")
	}
	var tenant int64
	if err == nil {
		tenant, err = st.Tenant(ctx, tenantName(sc), true)
	}
	if err != nil {
		return nil, errors.Join(err, st.Close())
	}
	return cdr.NewStoreSink(st, tenant, st.Close), nil
}

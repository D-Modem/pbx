package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/modules/dial"
	"github.com/D-Modem/pbx/service/ai"
	"github.com/D-Modem/pbx/service/transcript"
	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/store"
)

// startTranscripts starts the worker of the "transcripts" object, which
// makes a transcript and a summary of each call recording. It does
// nothing if the configuration has no "transcripts" object.
//
//   - dp: the dialplan, for the folder of the recordings of app.dial.
//   - pool: the AI servers; the worker needs them.
//   - hub: gets the "call.transcript" events; nil for none.
func startTranscripts(ctx context.Context, cfg *fileConfig, dp *core.Dialplan, pool *ai.Pool, hub *api.Hub, log *slog.Logger) error {
	if cfg.Transcripts == nil {
		return nil
	}
	if cfg.CDR == nil || !cfg.CDR.Database || cfg.Store == nil {
		return errors.New(`transcripts: they need "cdr" with "database": true and a "store"`)
	}
	octx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	st, err := store.Open(octx, cfg.Store.Database, cfg.Store.DSN)
	if err != nil {
		return err
	}
	v, err := st.Version(octx)
	if err == nil && v < store.TranscriptVersion {
		err = errors.New("transcripts: the database has no transcript columns; run dpbx -migrate")
	}
	var tenant int64
	if err == nil {
		tenant, err = st.Tenant(octx, tenantName(cfg.Store), true)
	}
	dir := dial.DefaultRecordDir
	if a, _ := dp.App("app.dial"); a != nil {
		if d, ok := a.(*dial.App); ok {
			dir = d.RecordDir()
		}
	}
	var events func(string, any)
	if hub != nil {
		events = hub.Event
	}
	var w *transcript.Worker
	if err == nil {
		w, err = transcript.New(*cfg.Transcripts, st, tenant, pool, dir, events, log)
	}
	if err != nil {
		return errors.Join(err, st.Close())
	}
	go func() {
		w.Run(ctx)
		st.Close()
	}()
	return nil
}

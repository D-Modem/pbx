package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/modules/dial"
	"github.com/D-Modem/pbx/service/ai"
	"github.com/D-Modem/pbx/service/analytics"
	"github.com/D-Modem/pbx/service/transcript"
	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/store"
)

// runner is a background worker of the call records.
type runner interface{ Run(ctx context.Context) }

// workerEnv is what a call record worker gets: the database, the
// tenant, the folder of the recordings and the events.
type workerEnv struct {
	st     *store.Store
	tenant int64
	dir    string            // the folder of the recordings of app.dial
	events func(string, any) // nil for no events
}

// startWorker opens the database for a call record worker, makes the
// worker and runs it until ctx ends. The worker closes the database
// when it stops.
//
//   - name: the configuration object, for the errors.
//   - version: the migration that the worker needs.
//   - dp: the dialplan, for the folder of the recordings of app.dial.
//   - hub: gets the events; nil for none.
//   - make: makes the worker.
func startWorker(ctx context.Context, cfg *fileConfig, name string, version int, dp *core.Dialplan, hub *api.Hub, make func(workerEnv) (runner, error)) error {
	if cfg.CDR == nil || !cfg.CDR.Database || cfg.Store == nil {
		return fmt.Errorf(`%s: they need "cdr" with "database": true and a "store"`, name)
	}
	octx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	st, err := store.Open(octx, cfg.Store.Database, cfg.Store.DSN)
	if err != nil {
		return err
	}
	env := workerEnv{st: st, dir: dial.DefaultRecordDir}
	v, err := st.Version(octx)
	if err == nil && v < version {
		err = fmt.Errorf("%s: the database has no %s columns; run dpbx -migrate", name, name)
	}
	if err == nil {
		env.tenant, err = st.Tenant(octx, tenantName(cfg.Store), true)
	}
	if a, _ := dp.App("app.dial"); a != nil {
		if d, ok := a.(*dial.App); ok {
			env.dir = d.RecordDir()
		}
	}
	if hub != nil {
		env.events = hub.Event
	}
	var w runner
	if err == nil {
		w, err = make(env)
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

// startTranscripts starts the worker of the "transcripts" object, which
// makes a transcript and a summary of each call recording, and the
// worker of the "analytics" object, which analyzes the transcripts. It
// does nothing for an object that the configuration does not have.
//
//   - dp: the dialplan, for the folder of the recordings of app.dial.
//   - pool: the AI servers; the transcripts need them.
//   - hub: gets the "call.transcript" and "call.analytics" events; nil
//     for none.
//   - notes: gets the notes of each call after the last worker; nil for
//     none.
func startTranscripts(ctx context.Context, cfg *fileConfig, dp *core.Dialplan, pool *ai.Pool, hub *api.Hub, notes noteSink, log *slog.Logger) error {
	if cfg.Analytics != nil && cfg.Transcripts == nil {
		return errors.New(`analytics: it needs "transcripts"`)
	}
	if notes != nil && cfg.Transcripts == nil {
		return errors.New(`crm: the notes need "transcripts"`)
	}
	// withNotes adds the call notes to the events of the last worker.
	withNotes := func(e workerEnv, last bool) func(string, any) {
		if notes == nil || !last {
			return e.events
		}
		return fanOut(e.events, callNotes(notes, e.st, e.tenant, log))
	}
	if cfg.Transcripts != nil {
		err := startWorker(ctx, cfg, "transcripts", store.TranscriptVersion, dp, hub, func(e workerEnv) (runner, error) {
			return transcript.New(*cfg.Transcripts, e.st, e.tenant, pool, e.dir, withNotes(e, cfg.Analytics == nil), log)
		})
		if err != nil {
			return err
		}
	}
	if cfg.Analytics != nil {
		return startWorker(ctx, cfg, "analytics", store.AnalyticsVersion, dp, hub, func(e workerEnv) (runner, error) {
			w, err := analytics.New(*cfg.Analytics, e.st, e.tenant, pool, e.dir, withNotes(e, true), log)
			if err == nil {
				cfg.analytics = func(ctx context.Context, from, to time.Time) (analytics.Summary, error) {
					calls, err := e.st.AnalyzedCalls(ctx, e.tenant, from, to)
					return analytics.Summarize(calls, cfg.Analytics.AlertRules(), cfg.Analytics.AlertBelow), err
				}
			}
			return w, err
		})
	}
	return nil
}

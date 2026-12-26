package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/modules/script"
	"github.com/D-Modem/pbx/service/lookup"
	"github.com/D-Modem/pbx/system/api"
)

// callerChain asks each caller lookup in turn and returns the first
// name (core.CallerLookup): the site sources first, then the CRM.
type callerChain []core.CallerLookup

// CallerName returns the first name that a lookup knows.
func (c callerChain) CallerName(ctx context.Context, number string) (string, bool) {
	for _, l := range c {
		if n, ok := l.CallerName(ctx, number); ok {
			return n, true
		}
	}
	return "", false
}

// eventScriptTime is the longest time of one event script.
const eventScriptTime = 30 * time.Second

// startLookups opens the named lookup sources and gives them to the
// apps and the scripts. It returns the sources, or nil with no
// "lookups" object.
//
//   - ctx: the event scripts stop when it ends.
//   - cfg: the configuration; Lookups passed Validate.
//   - sw: the switch, which gives the sources to the hosts.
//   - hub: the call events for the event scripts; nil for none.
func startLookups(ctx context.Context, cfg *fileConfig, sw *core.Switch, hub *api.Hub, log *slog.Logger) (*lookup.Set, error) {
	if cfg.Lookups == nil {
		return nil, nil
	}
	set, err := lookup.New(ctx, *cfg.Lookups, log)
	if err != nil {
		return nil, err
	}
	sw.SetLookups(set)
	if e := cfg.Lookups.Events; e != nil && hub != nil && (e.Start != "" || e.End != "") {
		ev, err := script.NewEvents(e.Dir, eventScriptTime, set, log)
		if err != nil {
			return nil, err
		}
		go runEventScripts(ctx, hub, ev, *e, log)
	}
	return set, nil
}

// runEventScripts runs the event scripts of the call starts and ends,
// one at a time, until ctx ends. When the scripts are slow, new events
// are lost; a call never waits for a script.
func runEventScripts(ctx context.Context, hub *api.Hub, ev *script.Events, cfg lookup.EventsConfig, log *slog.Logger) {
	events, stop := hub.Subscribe(256, nil)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			file, data := eventScript(e, cfg)
			if file == "" {
				continue
			}
			if err := ev.Run(ctx, file, data); err != nil {
				log.Warn("lookups: event script", "file", file, "err", err)
			}
		}
	}
}

// eventScript returns the script of an event and the data for its
// "caller" global; "" for an event with no script.
func eventScript(e api.Event, cfg lookup.EventsConfig) (string, map[string]any) {
	switch {
	case e.Type == "call.start" && e.Call != nil && cfg.Start != "":
		c := e.Call
		return cfg.Start, map[string]any{"event": "start", "id": c.ID, "from": c.From, "trunk": c.Trunk,
			"context": c.Context, "dest": c.Dest, "app": c.App, "time": c.Start.UTC().Format(time.RFC3339)}
	case e.Type == "call.end" && e.Record != nil && cfg.End != "":
		r := e.Record
		talk := 0
		if r.Answered != nil {
			talk = int(r.Ended.Sub(*r.Answered).Seconds())
		}
		return cfg.End, map[string]any{"event": "end", "id": r.ID, "from": r.Src, "dest": r.Dst, "trunk": r.Trunk,
			"context": r.Context, "app": r.App, "peer": r.Peer, "disposition": r.Disposition, "cause": r.Cause,
			"answered": r.Answered != nil, "seconds": talk, "recording": r.Recording,
			"time": r.Ended.UTC().Format(time.RFC3339)}
	}
	return "", nil
}

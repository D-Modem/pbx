package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/conference"
	"github.com/D-Modem/pbx/modules/dial"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/service/cluster"
	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/service/sites"
)

// newCollector makes the call counter of the wallboard and /metrics.
// It reads the calls, the queues and the rooms of dp, the hot desks of
// sw, the registrations of the SIP channel ch, and the nodes of the
// cluster node (nil for no cluster), and the bandwidth of the sites
// (nil for none).
func newCollector(sw *core.Switch, dp *core.Dialplan, ch module.Module, node *cluster.Node, st *sites.Set) *metrics.Collector {
	src := metrics.Sources{
		Calls:    dp.Calls,
		HotDesks: func() int { return len(sw.HotDesks()) },
		Queues: func() []metrics.Queue {
			a, _ := dp.App("app.queue")
			q, ok := a.(*dial.App)
			if !ok {
				return nil // no route uses queues
			}
			var out []metrics.Queue
			for _, s := range q.Queues() {
				mq := metrics.Queue{Name: s.Name, Waiting: s.Waiting, Longest: time.Duration(s.Longest) * time.Second, Members: len(s.Members),
					Level: s.Level, LevelCalls: s.Calls, Target: s.Target}
				for _, m := range s.Members {
					switch {
					case m.Busy:
						mq.Busy++
					case m.State == dial.StatePaused:
						mq.Paused++
					case m.State == dial.StateWrapup:
						mq.Wrapup++
					}
					mq.Agents = append(mq.Agents, metrics.Agent{Target: m.Target, State: m.State, Since: m.Since})
				}
				out = append(out, mq)
			}
			return out
		},
		Conferences: func() []metrics.Conference {
			a, _ := dp.App("app.conference")
			c, ok := a.(*conference.App)
			if !ok {
				return nil // no route uses conferences
			}
			var out []metrics.Conference
			for _, r := range c.Rooms() {
				out = append(out, metrics.Conference{Name: r.Name, Members: r.Members})
			}
			return out
		},
	}
	if node != nil {
		src.Cluster = clusterMetrics(node)
	}
	if st != nil {
		src.Sites = func() []metrics.Site {
			var out []metrics.Site
			for _, u := range st.Usage() {
				out = append(out, metrics.Site(u))
			}
			return out
		}
	}
	if s, ok := ch.(*sip.Channel); ok {
		src.Registrations = func() int { return len(s.Registrations()) }
	}
	return metrics.New(src)
}

// startMetrics serves /metrics for Prometheus until ctx ends, if the
// configuration has "metrics".
func startMetrics(ctx context.Context, cfg *fileConfig, c *metrics.Collector, log *slog.Logger) error {
	if cfg.Metrics == nil {
		return nil
	}
	mcfg := *cfg.Metrics
	var err error
	if mcfg.Listen, err = onNetwork(cfg.Networks, mcfg.Network, mcfg.Listen, "127.0.0.1:9180"); err != nil {
		return err
	}
	go func() {
		if err := c.Serve(ctx, &mcfg, log); err != nil {
			log.Error("dpbx: metrics server", "err", err)
		}
	}()
	return nil
}

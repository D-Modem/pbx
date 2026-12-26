package sip

import (
	"context"
	"fmt"
	"time"
)

// aliveState is the result of the last keepalive OPTIONS of a trunk.
type aliveState struct {
	up    bool
	err   string // why there was no response
	since time.Time
	rtt   time.Duration
}

// setAlive keeps the result of a keepalive OPTIONS. The time of the
// state stays the same while the state does not change.
func (t *trunk) setAlive(p TrunkProbe) {
	n := &aliveState{up: p.Status != 0, since: time.Now(), rtt: p.RTT}
	if p.Err != nil {
		n.err = p.Err.Error()
	}
	if old := t.alive.Load(); old != nil && old.up == n.up {
		n.since = old.since
	}
	t.alive.Store(n)
}

// keepaliveLoop sends an OPTIONS request to the current server of a
// trunk each keepalive interval, until ctx ends. Cloud phone systems
// (Microsoft Teams, Zoom) mark a trunk that sends no OPTIONS as down.
// A server that does not answer makes the next server current, so that
// the next calls go there.
func (c *Channel) keepaliveLoop(ctx context.Context, t *trunk) {
	every := time.Duration(t.cfg.Keepalive) * time.Second
	ep := c.endpointNamed(t.cfg.Network)
	for {
		if s, ok := t.hops.currentServer(); ok {
			p := c.probe(ctx, ep, t, s)
			if ctx.Err() != nil {
				return
			}
			t.setAlive(p)
			if p.Status == 0 {
				c.log.Warn("sip: trunk keepalive failed", "trunk", t.name, "server", s.addr, "err", p.Err)
				t.hops.failed(s.addr)
			}
		} else {
			t.setAlive(TrunkProbe{Err: fmt.Errorf("DNS gives no server for %s", t.hops.host)})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

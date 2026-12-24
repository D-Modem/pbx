package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/netip"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/service/cluster"
	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/service/sites"
	"github.com/D-Modem/pbx/system/api"
)

// kindSIPReg is the kind of the shared entries of the SIP
// registrations. The key is the SIP user and the value a sip.Binding.
const kindSIPReg = "sip.reg"

// removedFor is how long a removed registration stays in the shared
// state: longer than the longest registration (7200 seconds), so that
// an older copy cannot bring it back.
const removedFor = 3 * time.Hour

// startCluster joins the cluster of the "cluster" object, if the
// configuration has one, and serves it until ctx ends. The SIP channel
// starts as standby: it does not register its trunks until the node
// becomes active. Each REGISTER goes to the peers, and the
// registrations of the peers go into the channel, so that a standby
// node can ring the phones at once when it becomes active.
//
//   - cfg: the configuration.
//   - ch: the SIP channel.
//   - st: the sites, to send a branch node only the registrations of
//     its site; nil for none.
//   - log: the logger.
//
// It returns nil when there is no "cluster" object.
func startCluster(ctx context.Context, cfg *fileConfig, ch module.Module, st *sites.Set, log *slog.Logger) (*cluster.Node, error) {
	if cfg.Cluster == nil {
		return nil, nil
	}
	ccfg := *cfg.Cluster
	var err error
	if ccfg.Listen, err = onNetwork(cfg.Networks, ccfg.Network, ccfg.Listen, cluster.DefaultListen); err != nil {
		return nil, err
	}
	node, err := cluster.Listen(ccfg, log)
	if err != nil {
		return nil, err
	}
	if s, ok := ch.(*sip.Channel); ok {
		shareRegistrations(node, s, log)
		s.SetStandby(true)
		node.OnRole(func(active bool) { s.SetStandby(!active) })
		if node.Branch() {
			survive(node, s, ccfg.Check)
		}
	}
	node.SetFilter(siteFilter(st))
	go func() {
		if err := node.Run(ctx); err != nil {
			log.Error("dpbx: cluster", "err", err)
		}
	}()
	return node, nil
}

// shareRegistrations copies the SIP registrations of this node to the
// peers, and the registrations of the peers into the SIP channel.
//
//   - node: this node.
//   - s: the SIP channel.
//   - log: the logger.
func shareRegistrations(node *cluster.Node, s *sip.Channel, log *slog.Logger) {
	s.OnRegister(func(user string, b sip.Binding) {
		e := cluster.Entry{Kind: kindSIPReg, Key: user, Expires: b.Expires}
		if b.Expires.IsZero() {
			e.Expires = time.Now().Add(removedFor) // a removal
		} else {
			v, err := json.Marshal(b)
			if err != nil {
				return
			}
			e.Value = v
		}
		node.Set(e)
	})
	node.Subscribe(kindSIPReg, func(e cluster.Entry) {
		var b sip.Binding // a zero binding removes
		if !e.Removed() {
			if err := json.Unmarshal(e.Value, &b); err != nil {
				log.Warn("dpbx: cluster: bad registration", "user", e.Key, "err", err)
				return
			}
		}
		s.Learn(e.Key, b)
	})
}

// survive sets up the SIP channel of a branch node: it refuses the
// phones of the site until the node serves the site, and the node
// serves only when no SIP server of the head office answers.
//
//   - node: the branch node.
//   - s: the SIP channel.
//   - check: the SIP addresses of the head office.
func survive(node *cluster.Node, s *sip.Channel, check []string) {
	s.SetBranchIdle(true)
	node.OnRole(func(active bool) { s.SetBranchIdle(!active) })
	if len(check) == 0 {
		return
	}
	node.SetProbe(func(ctx context.Context) bool {
		for _, addr := range check {
			if s.Ping(ctx, addr) == nil {
				return true
			}
		}
		return false
	})
}

// siteFilter returns the filter of the entries for a branch node: the
// registrations of the users of its site, and all removals. nil sites
// give nil: a branch node gets all entries.
//
//   - st: the sites.
func siteFilter(st *sites.Set) func(site string, e cluster.Entry) bool {
	if st == nil {
		return nil
	}
	return func(site string, e cluster.Entry) bool {
		if e.Kind != kindSIPReg || e.Removed() {
			return true
		}
		var b sip.Binding
		if err := json.Unmarshal(e.Value, &b); err != nil {
			return false
		}
		addr, _ := netip.ParseAddrPort(b.Source)
		return st.Site(e.Key, addr.Addr()) == site
	}
}

// clusterNodes returns the nodes of the cluster for the control API.
func clusterNodes(node *cluster.Node) func() []api.ClusterNode {
	return func() []api.ClusterNode {
		var out []api.ClusterNode
		for _, m := range node.Members() {
			out = append(out, api.ClusterNode{Name: m.Name, Self: m.Self, Up: m.Up, Active: m.Active, Priority: m.Priority, LastSeen: m.LastSeen})
		}
		return out
	}
}

// clusterMetrics returns the nodes of the cluster for /metrics.
func clusterMetrics(node *cluster.Node) func() []metrics.Node {
	return func() []metrics.Node {
		var out []metrics.Node
		for _, m := range node.Members() {
			out = append(out, metrics.Node{Name: m.Name, Up: m.Up, Active: m.Active})
		}
		return out
	}
}

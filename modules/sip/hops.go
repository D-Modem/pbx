package sip

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// refreshAfter is the time after which hops looks up the servers
// again. The Go resolver does not give the TTL of the records.
const refreshAfter = 5 * time.Minute

// retryAfter is the time after which hops tries a failed lookup again.
const retryAfter = 30 * time.Second

// hops are the servers that the requests of a trunk go to: the servers
// of the proxy, or else of the provider host. A server that does not
// answer moves the trunk to the next server.
type hops struct {
	l         locator
	host      string     // the host of the next hop
	port      int        // its port; 0: look up SRV records
	transport string     // the transport of all servers
	provider  string     // the provider host when the next hop is a proxy, for the match; else empty
	pport     int        // the port of provider
	fallback  []hostPort // more hosts after host, for failover; none with a proxy

	mu      sync.Mutex
	servers []server         // in order of preference; empty if DNS failed
	match   []netip.AddrPort // the addresses that calls of the provider come from
	cur     int              // the index of the current server
	next    time.Time        // the time of the next lookup
	busy    bool             // a lookup runs
}

// newHops looks up the servers of a trunk.
//
//   - t: the trunk, with its host, port and transport.
//   - l: the DNS lookups.
//   - auto: select the transport with NAPTR and SRV records.
func newHops(t *trunk, l locator, auto bool) (*hops, error) {
	h := &hops{l: l, host: t.host, port: t.port, transport: t.cfg.Transport}
	if t.cfg.Proxy != "" {
		var err error
		if h.host, h.port, err = splitHostPort(t.cfg.Proxy); err != nil {
			return nil, err
		}
		h.provider, h.pport = t.host, t.port
	} else {
		for _, f := range t.cfg.Fallback {
			host, port, err := splitHostPort(f)
			if err != nil {
				return nil, fmt.Errorf("fallback %q: %w", f, err)
			}
			h.fallback = append(h.fallback, hostPort{host, port})
		}
	}
	if auto {
		h.transport = ""
	}
	h.lookup()
	if h.transport == "" {
		h.transport = "udp" // DNS failed: the default of RFC 3263
		if len(h.servers) > 0 {
			h.transport = h.servers[0].transport
		}
	}
	return h, nil
}

// lookup looks up the servers and the match. On a failure it keeps the
// servers that it has.
func (h *hops) lookup() {
	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()
	servers, err := locate(ctx, h.l, h.host, h.port, h.transport)
	tr := h.transport
	if err == nil {
		tr = servers[0].transport
	}
	// The servers of the fallback hosts come after the servers of the
	// host. They use the transport of the host.
	for _, f := range h.fallback {
		fs, ferr := locate(ctx, h.l, f.host, f.port, tr)
		if ferr != nil {
			slog.Warn("sip: trunk fallback host not resolved", "host", f.host, "err", ferr)
			continue
		}
		for i := range fs {
			fs[i].name = f.host
		}
		if err != nil {
			servers, err, tr = nil, nil, fs[0].transport
		}
		servers = append(servers, fs...)
	}
	match := addrsOf(servers)
	if h.provider != "" {
		// Calls can also come from the provider host itself.
		if ps, err := locate(ctx, h.l, h.provider, h.pport, tr); err == nil {
			match = append(match, addrsOf(ps)...)
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	h.busy = false
	if err != nil {
		slog.Warn("sip: trunk host not resolved", "host", h.host, "err", err)
		h.next = time.Now().Add(retryAfter)
		return
	}
	h.next = time.Now().Add(refreshAfter)
	// Keep the current server if it is still in the list.
	cur := 0
	if h.cur < len(h.servers) {
		cur = max(0, slices.Index(servers, h.servers[h.cur]))
	}
	h.servers, h.match, h.cur = servers, match, cur
}

// hostPort is a host name or address with a port; port 0 is the
// default.
type hostPort struct {
	host string
	port int
}

// nameOf returns the TLS name of the server at ap: the name of its
// fallback host, or else the host of the hops.
func (h *hops) nameOf(ap netip.AddrPort) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.servers {
		if s.addr == ap && s.name != "" {
			return s.name
		}
	}
	return h.host
}

// addrsOf returns the addresses of servers.
func addrsOf(servers []server) []netip.AddrPort {
	out := make([]netip.AddrPort, len(servers))
	for i, s := range servers {
		out[i] = s.addr
	}
	return out
}

// current returns the address of the current server, or an address
// that is not valid if DNS gave none. When the servers are old, it
// starts a new lookup in the background.
func (h *hops) current() netip.AddrPort {
	s, _ := h.currentServer()
	return s.addr
}

// currentServer returns the current server, and false if DNS gave
// none. When the servers are old, it starts a new lookup in the
// background.
func (h *hops) currentServer() (server, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.busy && time.Now().After(h.next) {
		h.busy = true
		go h.lookup()
	}
	if len(h.servers) == 0 {
		return server{}, false
	}
	return h.servers[h.cur], true
}

// failed tells that the server at ap did not answer. If ap is the
// current server, the next server becomes current. It returns true if
// the trunk has more than one server, so that the request can go to the
// next one.
func (h *hops) failed(ap netip.AddrPort) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.servers) < 2 {
		return false
	}
	if h.servers[h.cur].addr == ap {
		h.cur = (h.cur + 1) % len(h.servers)
	}
	return true
}

// count returns the number of servers.
func (h *hops) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.servers)
}

// from tells if a request from ap comes from a server of the provider.
func (h *hops) from(ap netip.AddrPort) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.match, ap)
}

// Package publicip finds the public IP addresses of D-PBX behind NAT. A
// Watcher asks its sources at an interval: STUN servers, HTTP pages
// that give the address as text, or the address of a local interface.
// When an address changes, the Watcher tells its subscribers, for
// example the SIP channel and the dynamic DNS.
package publicip

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Config is the "public_ip" object of the configuration file.
type Config struct {
	// Sources are the places to ask, in order, until one gives an
	// address: "stun:host:port", an "http://" or "https://" URL, or
	// "interface:name". Other packages can add schemes, for example
	// "upnp". Default: DefaultSources.
	Sources []string `json:"sources"`
	// Interval is the seconds between two checks; default 300.
	Interval int `json:"interval"`
	// IPv6 also finds the public IPv6 address.
	IPv6 bool `json:"ipv6"`
}

// DefaultSources are two public STUN servers.
var DefaultSources = []string{"stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302"}

// Source gives one public address.
type Source interface {
	// Lookup returns the public address of a family.
	//
	//   - v6: false for IPv4, true for IPv6.
	Lookup(ctx context.Context, v6 bool) (netip.Addr, error)
}

// NewSource makes a source from the text after "scheme:".
type NewSource func(rest string) (Source, error)

var (
	schemesMu sync.Mutex
	schemes   = map[string]NewSource{}
)

// RegisterScheme adds a source scheme. Call it in init.
//
//   - scheme: the text before the first ":", for example "upnp".
//   - f: makes the source.
func RegisterScheme(scheme string, f NewSource) {
	schemesMu.Lock()
	defer schemesMu.Unlock()
	schemes[scheme] = f
}

// parseSource makes the source of one entry of Config.Sources.
func parseSource(s string) (Source, error) {
	scheme, rest, _ := strings.Cut(s, ":")
	if scheme == "http" || scheme == "https" {
		return httpSource{url: s}, nil
	}
	schemesMu.Lock()
	f, ok := schemes[scheme]
	schemesMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("publicip: source %q: unknown scheme %q", s, scheme)
	}
	return f(rest)
}

// Addrs are the public addresses. An address that is not valid is not
// known.
type Addrs struct {
	V4 netip.Addr
	V6 netip.Addr
}

// Watcher finds the public addresses at an interval.
type Watcher struct {
	sources  []Source
	names    []string // the entries of Config.Sources, for the log
	interval time.Duration
	ipv6     bool
	log      *slog.Logger

	mu    sync.Mutex
	addrs Addrs
	subs  map[int]func(Addrs)
	next  int
	check chan struct{} // a request for a check now
}

// New checks the configuration and makes a Watcher. Run starts it.
func New(cfg Config, log *slog.Logger) (*Watcher, error) {
	names := cfg.Sources
	if len(names) == 0 {
		names = DefaultSources
	}
	w := &Watcher{
		names:    names,
		interval: time.Duration(cmp.Or(cfg.Interval, 300)) * time.Second,
		ipv6:     cfg.IPv6,
		log:      log,
		subs:     map[int]func(Addrs){},
		check:    make(chan struct{}, 1),
	}
	if cfg.Interval < 0 {
		return nil, errors.New("publicip: interval is negative")
	}
	for _, n := range names {
		s, err := parseSource(n)
		if err != nil {
			return nil, err
		}
		w.sources = append(w.sources, s)
	}
	return w, nil
}

// Run checks the addresses at once and then at each interval, until ctx
// ends.
func (w *Watcher) Run(ctx context.Context) {
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		w.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.check:
		}
	}
}

// CheckSoon asks Run for a check now, for example after a link to the
// internet came up again.
func (w *Watcher) CheckSoon() {
	select {
	case w.check <- struct{}{}:
	default:
	}
}

// Check asks the sources once. If an address changed, it tells the
// subscribers. An address that no source gives keeps its last value.
func (w *Watcher) Check(ctx context.Context) {
	got := w.Current()
	if a, ok := w.lookup(ctx, false); ok {
		got.V4 = a
	}
	if w.ipv6 {
		if a, ok := w.lookup(ctx, true); ok {
			got.V6 = a
		}
	}
	w.set(got)
}

// lookup asks the sources in order for one family, until one gives an
// address.
func (w *Watcher) lookup(ctx context.Context, v6 bool) (netip.Addr, bool) {
	for i, s := range w.sources {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		a, err := s.Lookup(sctx, v6)
		cancel()
		if err == nil && a.IsValid() && a.Is6() == v6 && !a.Is4In6() {
			return a, true
		}
		if err == nil {
			err = fmt.Errorf("address %v is not of the family", a)
		}
		w.log.Debug("publicip: source failed", "source", w.names[i], "v6", v6, "err", err)
	}
	return netip.Addr{}, false
}

// set stores the addresses and tells the subscribers if they changed.
func (w *Watcher) set(a Addrs) {
	w.mu.Lock()
	if a == w.addrs {
		w.mu.Unlock()
		return
	}
	old := w.addrs
	w.addrs = a
	subs := make([]func(Addrs), 0, len(w.subs))
	for _, f := range w.subs {
		subs = append(subs, f)
	}
	w.mu.Unlock()
	w.log.Info("publicip: address changed", "old4", old.V4, "new4", a.V4, "old6", old.V6, "new6", a.V6)
	if a.V4.IsValid() && !isPublic(a.V4) {
		w.log.Warn("publicip: the address is not public; calls from outside cannot come in (carrier-grade NAT?)", "addr", a.V4)
	}
	for _, f := range subs {
		f(a)
	}
}

// isPublic tells if a is a global address that is not private or
// shared (RFC 6598, 100.64.0.0/10).
func isPublic(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a)
}

// cgnat is the shared address space of carrier-grade NAT (RFC 6598).
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Current returns the last addresses.
func (w *Watcher) Current() Addrs {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.addrs
}

// PublicIP returns the last IPv4 address (module.PublicIP).
func (w *Watcher) PublicIP() netip.Addr { return w.Current().V4 }

// Subscribe calls f after each change of the addresses, until the
// returned function is called. f must not block.
func (w *Watcher) Subscribe(f func(Addrs)) (cancel func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := w.next
	w.next++
	w.subs[id] = f
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.subs, id)
	}
}

// OnPublicIP calls f after each change of the IPv4 address
// (module.PublicIP).
func (w *Watcher) OnPublicIP(f func(netip.Addr)) (cancel func()) {
	var mu sync.Mutex
	last := w.Current().V4
	return w.Subscribe(func(a Addrs) {
		mu.Lock()
		changed := a.V4 != last
		last = a.V4
		mu.Unlock()
		if changed {
			f(a.V4)
		}
	})
}

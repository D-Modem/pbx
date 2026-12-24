// Package ddns keeps host names at the public address of D-PBX
// (dynamic DNS). When the publicip Watcher finds a new address, the
// Updater sends it to the DNS provider of each name.
package ddns

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/D-Modem/pbx/service/dnsprov"
	"github.com/D-Modem/pbx/service/publicip"
)

// Name is one host name to keep at the public address.
type Name struct {
	// Name is the host name, for example "pbx.example.net".
	Name string `json:"name"`
	// Provider is the name of a provider in "dns.providers".
	Provider string `json:"provider"`
	// IPv6 also sets the AAAA record. It needs "public_ip.ipv6".
	IPv6 bool `json:"ipv6"`
	// TTL is the time to live of the records, in seconds; default 60.
	// Only the zone providers (Cloudflare, RFC 2136) use it.
	TTL int `json:"ttl"`
}

// refreshEvery is the time after which the Updater sends the address
// again with no change. Some services remove a name with no updates.
const refreshEvery = 24 * time.Hour

// retryFirst and retryMax are the first and the longest wait after a
// failed update.
const (
	retryFirst = time.Minute
	retryMax   = time.Hour
)

// state is the state of one name.
type state struct {
	Name
	prov    dnsprov.Provider
	sent    publicip.Addrs // the addresses that the provider has
	at      time.Time      // the time of the last good update
	retry   time.Duration  // the wait after the last failure; 0 after a good update
	due     time.Time      // the time of the next try after a failure
	stopped error          // a permanent error: no more tries
}

// Updater keeps the names at the public address.
type Updater struct {
	names []*state
	log   *slog.Logger
	kick  chan struct{}
	now   func() time.Time // tests replace it
}

// New checks the names against the providers.
func New(names []Name, provs dnsprov.Set, log *slog.Logger) (*Updater, error) {
	u := &Updater{log: log, kick: make(chan struct{}, 1), now: time.Now}
	for i, n := range names {
		p, ok := provs[n.Provider]
		if !ok {
			return nil, fmt.Errorf("dns.ddns[%d]: no provider %q in dns.providers", i, n.Provider)
		}
		if n.Name == "" {
			return nil, fmt.Errorf("dns.ddns[%d]: no name", i)
		}
		_, upd := p.(dnsprov.AddressUpdater)
		_, zone := p.(dnsprov.Zone)
		if !upd && !zone {
			return nil, fmt.Errorf("dns.ddns[%d]: provider %q cannot set addresses", i, n.Provider)
		}
		n.TTL = cmp.Or(n.TTL, 60)
		u.names = append(u.names, &state{Name: n, prov: p})
	}
	return u, nil
}

// Run sends the address of each name now, after each change of the
// public address, and once a day, until ctx ends.
//
//   - w: the source of the public address.
func (u *Updater) Run(ctx context.Context, w *publicip.Watcher) {
	cancel := w.Subscribe(func(publicip.Addrs) { u.Kick() })
	defer cancel()
	t := time.NewTicker(retryFirst)
	defer t.Stop()
	for {
		u.Sync(ctx, w.Current())
		select {
		case <-ctx.Done():
			return
		case <-u.kick:
		case <-t.C:
		}
	}
}

// Kick asks Run to look at the names now.
func (u *Updater) Kick() {
	select {
	case u.kick <- struct{}{}:
	default:
	}
}

// Sync sends the addresses to each name that needs them: a name with
// other addresses, a name with no update for one day, or a name whose
// retry time came. A name with a permanent error gets no tries.
func (u *Updater) Sync(ctx context.Context, a publicip.Addrs) {
	now := u.now()
	for _, s := range u.names {
		want := a
		if !s.IPv6 {
			want.V6 = netip.Addr{}
		}
		if !want.V4.IsValid() && !want.V6.IsValid() {
			continue // no address yet
		}
		switch {
		case s.stopped != nil:
			continue
		case s.retry > 0 && now.Before(s.due):
			continue
		case want == s.sent && now.Sub(s.at) < refreshEvery:
			continue
		}
		err := dnsprov.UpdateAddress(ctx, s.prov, s.Name.Name, want.V4, want.V6, s.TTL)
		switch {
		case err == nil:
			u.log.Info("ddns: name updated", "name", s.Name.Name, "v4", want.V4, "v6", want.V6)
			s.sent, s.at, s.retry = want, now, 0
		case errors.Is(err, dnsprov.ErrPermanent):
			u.log.Error("ddns: update refused; no more tries until the configuration changes", "name", s.Name.Name, "err", err)
			s.stopped = err
		default:
			s.retry = min(max(2*s.retry, retryFirst), retryMax)
			s.due = now.Add(s.retry)
			u.log.Warn("ddns: update failed", "name", s.Name.Name, "err", err, "retry", s.retry)
		}
	}
}

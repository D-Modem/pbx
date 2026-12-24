// Package dnsprov changes DNS records at DNS providers. Dynamic DNS,
// the DNS checks of ACME and the SIP records of D-PBX use it.
//
// A provider can do one or both of these:
//
//   - AddressUpdater: it sets the address of a host name. All dynamic
//     DNS services can do this (DynDNS2, No-IP, Dynu, DuckDNS).
//   - Zone: it sets any record set of a zone (Cloudflare, RFC 2136).
//
// A new provider is a new file that registers its type in init.
package dnsprov

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/D-Modem/pbx/internal/typed"
)

// AddressUpdater sets the addresses of a host name.
type AddressUpdater interface {
	// UpdateAddress sets the A and AAAA records of name. An address
	// that is not valid stays as it is.
	UpdateAddress(ctx context.Context, name string, v4, v6 netip.Addr) error
}

// Zone sets the record sets of a DNS zone.
type Zone interface {
	// SetRecords replaces the records of one name and type.
	//
	//   - name: the full name, with no final dot.
	//   - rtype: "A", "AAAA", "TXT", "SRV", "NAPTR" or "CNAME".
	//   - values: the data of each record, as in a zone file, for
	//     example "10 60 5060 pbx.example.net." for SRV.
	//   - ttl: the time to live in seconds.
	SetRecords(ctx context.Context, name, rtype string, values []string, ttl int) error
	// DeleteRecords removes the records of one name and type.
	DeleteRecords(ctx context.Context, name, rtype string) error
}

// Provider is a configured DNS provider: an AddressUpdater, a Zone or
// both.
type Provider any

// ErrPermanent wraps an error that a new try cannot repair, for
// example a bad password. The caller stops until the configuration
// changes.
var ErrPermanent = errors.New("dnsprov: permanent error")

// ErrNotSupported tells that a provider cannot change a record type.
var ErrNotSupported = errors.New("dnsprov: not supported by the provider")

// providers are the types of providers.
var providers = typed.NewRegistry[Provider]("dns provider")

// Register adds a type of provider. Call it in init.
func Register(name string, f func(json.RawMessage) (Provider, error)) {
	providers.Register(name, f)
}

// Types returns the types of providers.
func Types() []string { return providers.Names() }

// Open makes a provider from its configuration object, which has
// "type".
func Open(raw json.RawMessage) (Provider, error) { return providers.Open(raw) }

// Config are the "providers" of the "dns" object: the configuration of
// each provider, by a name that the other settings use.
type Config map[string]json.RawMessage

// Set are the configured providers, by name.
type Set map[string]Provider

// OpenAll makes all providers of a configuration.
func OpenAll(cfg Config) (Set, error) {
	out := make(Set, len(cfg))
	for name, raw := range cfg {
		p, err := Open(raw)
		if err != nil {
			return nil, fmt.Errorf("dns.providers.%s: %w", name, err)
		}
		out[name] = p
	}
	return out, nil
}

// UpdateAddress sets the addresses of a host name with a provider. It
// uses AddressUpdater if the provider has it, or else Zone.
//
//   - ttl: the time to live of the records, for a Zone.
func UpdateAddress(ctx context.Context, p Provider, name string, v4, v6 netip.Addr, ttl int) error {
	if u, ok := p.(AddressUpdater); ok {
		return u.UpdateAddress(ctx, name, v4, v6)
	}
	z, ok := p.(Zone)
	if !ok {
		return ErrNotSupported
	}
	var errs []error
	if v4.IsValid() {
		errs = append(errs, z.SetRecords(ctx, name, "A", []string{v4.String()}, ttl))
	}
	if v6.IsValid() {
		errs = append(errs, z.SetRecords(ctx, name, "AAAA", []string{v6.String()}, ttl))
	}
	return errors.Join(errs...)
}

// fqdn returns a name with no final dot, in lower case.
func fqdn(name string) string { return strings.ToLower(strings.TrimSuffix(name, ".")) }

// inZone tells if name is zone or a name below zone.
func inZone(name, zone string) bool {
	name, zone = fqdn(name), fqdn(zone)
	return name == zone || strings.HasSuffix(name, "."+zone)
}

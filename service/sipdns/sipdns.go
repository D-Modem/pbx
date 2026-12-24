// Package sipdns publishes the DNS records that let phones and other
// SIP servers find D-PBX by its SIP domain (RFC 3263): SRV records for
// each transport, and NAPTR records that select the transport. It sets
// them through a DNS provider of service/dnsprov.
//
// For the domain "example.net" and the host "pbx.example.net", with
// UDP on 5060 and TLS on 5061, the records are:
//
//	example.net.            NAPTR 10 50 "s" "SIPS+D2T" "" _sips._tcp.example.net.
//	example.net.            NAPTR 20 50 "s" "SIP+D2U" "" _sip._udp.example.net.
//	_sips._tcp.example.net. SRV   10 50 5061 pbx.example.net.
//	_sip._udp.example.net.  SRV   10 50 5060 pbx.example.net.
//
// The A and AAAA records of the host come from the dynamic DNS
// (service/ddns) or from the operator.
package sipdns

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/service/dnsprov"
)

// Domain is one SIP domain to publish.
type Domain struct {
	Domain   string         `json:"domain"`   // the SIP domain, for example "example.net"
	Host     string         `json:"host"`     // the host name of D-PBX, for example "pbx.example.net"
	Provider string         `json:"provider"` // the name of a provider in dns.providers that can set SRV and NAPTR records
	Ports    map[string]int `json:"ports"`    // "udp", "tcp" or "tls" to the port; default the SIP port on UDP
	NoNAPTR  bool           `json:"no_naptr"` // set only the SRV records
	TTL      int            `json:"ttl"`      // the time to live in seconds; default 300
}

// Record is one record set: one name and one type.
type Record struct {
	Name   string   // the full name, with no final dot
	Type   string   // "SRV" or "NAPTR"
	Values []string // the data of each record, as in a zone file
}

// transport is the DNS form of one SIP transport.
type transport struct {
	key     string // the key in Domain.Ports
	service string // the NAPTR service
	srv     string // the label of the SRV records
	order   int    // the NAPTR order: the most secure first
}

// transports are the known transports, in the order of preference.
var transports = []transport{
	{"tls", "SIPS+D2T", "_sips._tcp", 10},
	{"tcp", "SIP+D2T", "_sip._tcp", 20},
	{"udp", "SIP+D2U", "_sip._udp", 30},
}

// Records returns the records of a domain, NAPTR first. It does not
// check the domain: call check first.
func Records(d Domain) []Record {
	domain, host := strings.TrimSuffix(d.Domain, "."), strings.TrimSuffix(d.Host, ".")
	var naptr []string
	var out []Record
	for _, t := range transports {
		port, ok := d.Ports[t.key]
		if !ok {
			continue
		}
		name := t.srv + "." + domain
		out = append(out, Record{Name: name, Type: "SRV", Values: []string{fmt.Sprintf("10 50 %d %s.", port, host)}})
		naptr = append(naptr, fmt.Sprintf(`%d 50 "s" "%s" "" %s.`, t.order, t.service, name))
	}
	if !d.NoNAPTR {
		out = slices.Insert(out, 0, Record{Name: domain, Type: "NAPTR", Values: naptr})
	}
	return out
}

// check fills the defaults of a domain and checks it.
//
//   - sipPort: the UDP port of D-PBX, the default of Ports.
func check(d *Domain, sipPort int) error {
	if d.Domain == "" || d.Host == "" {
		return errors.New("a domain needs domain and host")
	}
	if len(d.Ports) == 0 {
		d.Ports = map[string]int{"udp": sipPort}
	}
	for k, p := range d.Ports {
		if !slices.ContainsFunc(transports, func(t transport) bool { return t.key == k }) {
			return fmt.Errorf("ports: %q is not udp, tcp or tls", k)
		}
		if p < 1 || p > 65535 {
			return fmt.Errorf("ports: %s port %d is not 1 to 65535", k, p)
		}
	}
	d.TTL = cmp.Or(d.TTL, 300)
	return nil
}

// refreshEvery is the time after which Publisher sets the records
// again, in case a person or a different program changed them.
const refreshEvery = 24 * time.Hour

// retryAfter is the time after which Publisher tries again after an
// error that is not permanent.
const retryAfter = 5 * time.Minute

// entry is one domain with its provider.
type entry struct {
	Domain
	zone dnsprov.Zone
}

// Publisher sets the records of the SIP domains.
type Publisher struct {
	domains []entry
	log     *slog.Logger
}

// New checks the domains against the providers.
//
//   - domains: the "sip" list of the "dns" object.
//   - provs: the configured providers.
//   - sipPort: the UDP port of D-PBX.
func New(domains []Domain, provs dnsprov.Set, sipPort int, log *slog.Logger) (*Publisher, error) {
	p := &Publisher{log: log}
	for i, d := range domains {
		if err := check(&d, sipPort); err != nil {
			return nil, fmt.Errorf("dns.sip[%d]: %w", i, err)
		}
		prov, ok := provs[d.Provider]
		if !ok {
			return nil, fmt.Errorf("dns.sip[%d]: no provider %q in dns.providers", i, d.Provider)
		}
		zone, ok := prov.(dnsprov.Zone)
		if !ok {
			return nil, fmt.Errorf("dns.sip[%d]: provider %q cannot set SRV records", i, d.Provider)
		}
		p.domains = append(p.domains, entry{d, zone})
	}
	return p, nil
}

// Publish sets the records of all domains once. It returns the errors
// of all domains.
func (p *Publisher) Publish(ctx context.Context) error {
	var errs []error
	for _, d := range p.domains {
		for _, r := range Records(d.Domain) {
			if err := d.zone.SetRecords(ctx, r.Name, r.Type, r.Values, d.TTL); err != nil {
				errs = append(errs, fmt.Errorf("sipdns: %s %s: %w", r.Name, r.Type, err))
			}
		}
	}
	return errors.Join(errs...)
}

// Run sets the records now and once a day, until ctx ends. After an
// error it tries again in 5 minutes. After a permanent error, or a
// record type that the provider cannot set, it stops.
func (p *Publisher) Run(ctx context.Context) {
	for {
		wait := refreshEvery
		err := p.Publish(ctx)
		switch {
		case err == nil:
			p.log.Info("sipdns: records set", "domains", len(p.domains))
		case errors.Is(err, dnsprov.ErrPermanent), errors.Is(err, dnsprov.ErrNotSupported):
			p.log.Error("sipdns: the provider refused the records; no more tries until the configuration changes", "err", err)
			return
		default:
			p.log.Warn("sipdns: records not set; trying again", "err", err, "in", retryAfter)
			wait = retryAfter
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

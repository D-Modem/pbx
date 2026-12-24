package dnsprov

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"

	"github.com/D-Modem/pbx/internal/typed"
)

// RFC2136 is the configuration of a name server that takes dynamic
// updates (RFC 2136), for example BIND, Knot or PowerDNS, with a TSIG
// key (RFC 8945).
type RFC2136 struct {
	// Server is the host:port of the primary name server of the zone.
	Server string `json:"server"`
	// Zone is the zone name, for example "example.net".
	Zone string `json:"zone"`
	// KeyName is the name of the TSIG key; empty sends updates with no
	// key.
	KeyName string `json:"key_name"`
	// Secret is the TSIG key in base64.
	Secret string `json:"secret"`
	// Algorithm is "hmac-sha256" (the default), "hmac-sha512" or
	// "hmac-sha1".
	Algorithm string `json:"algorithm"`
	// TCP sends the updates over TCP.
	TCP bool `json:"tcp"`
}

// tsigAlgorithms are the TSIG algorithms that D-PBX accepts.
var tsigAlgorithms = map[string]string{
	"hmac-sha256": dns.HmacSHA256,
	"hmac-sha512": dns.HmacSHA512,
	"hmac-sha1":   dns.HmacSHA1,
}

func init() {
	Register("rfc2136", func(raw json.RawMessage) (Provider, error) {
		var c RFC2136
		if err := typed.Decode(raw, &c); err != nil {
			return nil, err
		}
		if c.Zone == "" || c.Server == "" {
			return nil, errors.New("server and zone are necessary")
		}
		if _, _, err := net.SplitHostPort(c.Server); err != nil {
			c.Server = net.JoinHostPort(c.Server, "53")
		}
		alg, ok := tsigAlgorithms[strings.ToLower(cmp.Or(c.Algorithm, "hmac-sha256"))]
		if !ok {
			return nil, fmt.Errorf("algorithm %q is not hmac-sha256, hmac-sha512 or hmac-sha1", c.Algorithm)
		}
		if (c.KeyName == "") != (c.Secret == "") {
			return nil, errors.New("key_name and secret go together")
		}
		return &rfc2136{cfg: c, alg: alg}, nil
	})
}

// rfc2136 sends dynamic updates.
type rfc2136 struct {
	cfg RFC2136
	alg string // the TSIG algorithm name
}

// send signs and sends one update message.
func (r *rfc2136) send(ctx context.Context, m *dns.Msg) error {
	cl := &dns.Client{Timeout: 10 * time.Second}
	if r.cfg.TCP {
		cl.Net = "tcp"
	}
	if r.cfg.KeyName != "" {
		key := dns.Fqdn(r.cfg.KeyName)
		cl.TsigSecret = map[string]string{key: r.cfg.Secret}
		m.SetTsig(key, r.alg, 300, time.Now().Unix())
	}
	in, _, err := cl.ExchangeContext(ctx, m, r.cfg.Server)
	if err != nil {
		return fmt.Errorf("rfc2136 %s: %w", r.cfg.Server, err)
	}
	switch in.Rcode {
	case dns.RcodeSuccess:
		return nil
	case dns.RcodeRefused, dns.RcodeNotAuth, dns.RcodeNotZone:
		return fmt.Errorf("%w: rfc2136 %s: %s", ErrPermanent, r.cfg.Server, dns.RcodeToString[in.Rcode])
	default:
		return fmt.Errorf("rfc2136 %s: %s", r.cfg.Server, dns.RcodeToString[in.Rcode])
	}
}

// update makes an update message for the zone, with the old record set
// of name and type removed.
func (r *rfc2136) update(name, rtype string) (*dns.Msg, error) {
	if !inZone(name, r.cfg.Zone) {
		return nil, fmt.Errorf("%w: %s is not in the zone %s", ErrPermanent, name, r.cfg.Zone)
	}
	t, ok := dns.StringToType[rtype]
	if !ok {
		return nil, fmt.Errorf("%w: type %s", ErrNotSupported, rtype)
	}
	m := new(dns.Msg)
	m.SetUpdate(dns.Fqdn(fqdn(r.cfg.Zone)))
	m.RemoveRRset([]dns.RR{&dns.ANY{Hdr: dns.RR_Header{Name: dns.Fqdn(fqdn(name)), Rrtype: t, Class: dns.ClassINET}}})
	return m, nil
}

// SetRecords replaces the records of one name and type in one update,
// so that the name always has an answer.
func (r *rfc2136) SetRecords(ctx context.Context, name, rtype string, values []string, ttl int) error {
	m, err := r.update(name, rtype)
	if err != nil {
		return err
	}
	rrs := make([]dns.RR, 0, len(values))
	for _, v := range values {
		rr, err := parseRR(name, rtype, v, ttl)
		if err != nil {
			return err
		}
		rrs = append(rrs, rr)
	}
	m.Insert(rrs)
	return r.send(ctx, m)
}

// DeleteRecords removes the records of one name and type.
func (r *rfc2136) DeleteRecords(ctx context.Context, name, rtype string) error {
	m, err := r.update(name, rtype)
	if err != nil {
		return err
	}
	return r.send(ctx, m)
}

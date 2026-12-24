// Package dnsclient sends the DNS queries that the Go resolver does not
// send: NAPTR lookups (RFC 3403).
package dnsclient

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// NAPTR is one NAPTR record (RFC 3403).
type NAPTR struct {
	Order       uint16
	Preference  uint16
	Flags       string // for example "s": the next lookup is SRV
	Service     string // for example "SIP+D2U"
	Regexp      string
	Replacement string // the next name to look up, with no final dot
}

// ErrNotFound tells that the name has no records of the type.
var ErrNotFound = errors.New("dnsclient: no records")

// Client sends DNS queries to the name servers of the system.
type Client struct {
	Servers []string      // host:port of the name servers; empty: read /etc/resolv.conf
	Timeout time.Duration // for one query to one server; default 3 seconds
}

// resolvConf is the file with the name servers of the system.
const resolvConf = "/etc/resolv.conf"

// servers returns the name servers to ask, in order.
func (c *Client) servers() ([]string, error) {
	if len(c.Servers) > 0 {
		return c.Servers, nil
	}
	conf, err := dns.ClientConfigFromFile(resolvConf)
	if err != nil {
		return nil, fmt.Errorf("dnsclient: %w", err)
	}
	out := make([]string, 0, len(conf.Servers))
	for _, s := range conf.Servers {
		out = append(out, net.JoinHostPort(s, conf.Port))
	}
	return out, nil
}

// Exchange sends one query to the name servers, one after the other,
// until one of them answers. A truncated answer over UDP is asked
// again over TCP.
//
//   - ctx: ends the query.
//   - msg: the query.
func (c *Client) Exchange(ctx context.Context, msg *dns.Msg) (*dns.Msg, error) {
	servers, err := c.servers()
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return nil, errors.New("dnsclient: no name servers")
	}
	timeout := cmp.Or(c.Timeout, 3*time.Second)
	var last error
	for _, s := range servers {
		cl := &dns.Client{Timeout: timeout}
		in, _, err := cl.ExchangeContext(ctx, msg, s)
		if err == nil && in.Truncated {
			cl.Net = "tcp"
			in, _, err = cl.ExchangeContext(ctx, msg, s)
		}
		if err == nil {
			return in, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		last = err
	}
	return nil, fmt.Errorf("dnsclient: %w", last)
}

// LookupNAPTR returns the NAPTR records of a name, by order and then
// by preference.
func (c *Client) LookupNAPTR(ctx context.Context, name string) ([]NAPTR, error) {
	msg := new(dns.Msg)
	msg.SetQuestion(dns.Fqdn(name), dns.TypeNAPTR)
	in, err := c.Exchange(ctx, msg)
	if err != nil {
		return nil, err
	}
	if in.Rcode != dns.RcodeSuccess && in.Rcode != dns.RcodeNameError {
		return nil, fmt.Errorf("dnsclient: NAPTR %s: %s", name, dns.RcodeToString[in.Rcode])
	}
	var out []NAPTR
	for _, rr := range in.Answer {
		if n, ok := rr.(*dns.NAPTR); ok {
			out = append(out, NAPTR{
				Order: n.Order, Preference: n.Preference,
				Flags: n.Flags, Service: n.Service, Regexp: n.Regexp,
				Replacement: strings.TrimSuffix(n.Replacement, "."),
			})
		}
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	slices.SortStableFunc(out, func(a, b NAPTR) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.Preference, b.Preference))
	})
	return out, nil
}

package sip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"

	"github.com/D-Modem/pbx/internal/dnsclient"
)

// server is one address to send the requests of a trunk to.
type server struct {
	transport string // "udp", "tcp" or "tls"
	addr      netip.AddrPort
	name      string // the TLS name of a fallback host; empty: the name of the hops
}

// locator has the DNS lookups that locate needs. Tests replace it.
type locator interface {
	LookupNAPTR(ctx context.Context, name string) ([]dnsclient.NAPTR, error)
	LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error)
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// sysLocator sends the lookups to the name servers of the system.
type sysLocator struct {
	*net.Resolver
	naptr dnsclient.Client
}

// LookupNAPTR returns the NAPTR records of a name.
func (s sysLocator) LookupNAPTR(ctx context.Context, name string) ([]dnsclient.NAPTR, error) {
	return s.naptr.LookupNAPTR(ctx, name)
}

// dnsLocator is the locator of the trunks. Tests replace it.
var dnsLocator locator = sysLocator{Resolver: net.DefaultResolver}

// naptrServices maps the NAPTR services of SIP (RFC 3263) to the
// transports.
var naptrServices = map[string]string{"SIP+D2U": "udp", "SIP+D2T": "tcp", "SIPS+D2T": "tls"}

// autoOrder is the order of the SRV lookups of a host with no NAPTR
// records, when the trunk has no transport.
var autoOrder = []string{"udp", "tcp", "tls"}

// maxServers is the largest number of addresses that locate returns.
const maxServers = 16

// errNoServer tells that DNS gave no address for a host.
var errNoServer = errors.New("no address")

// locate finds the servers of a SIP host, as RFC 3263 tells. All
// servers have the same transport.
//
//   - host: the host name or IP address.
//   - port: the port, or 0 to look up SRV records.
//   - transport: "udp", "tcp" or "tls", or "" to select the transport
//     with NAPTR records.
//
// It returns the servers in order of preference.
func locate(ctx context.Context, l locator, host string, port int, transport string) ([]server, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		tr := orUDP(transport)
		return []server{{transport: tr, addr: netip.AddrPortFrom(a.Unmap(), uint16(portOr(port, tr)))}}, nil
	}
	if port != 0 {
		tr := orUDP(transport)
		return lookupA(ctx, l, host, port, tr)
	}
	if transport == "" {
		if s, err := locateNAPTR(ctx, l, host); err == nil {
			return s, nil
		}
		for _, tr := range autoOrder {
			if s, err := lookupSRV(ctx, l, host, tr); err == nil {
				return s, nil
			}
		}
		return lookupA(ctx, l, host, 0, "udp")
	}
	if s, err := lookupSRV(ctx, l, host, transport); err == nil {
		return s, nil
	}
	return lookupA(ctx, l, host, 0, transport)
}

// locateNAPTR follows the NAPTR records of SIP to their SRV records,
// in the order of the NAPTR records. It returns the servers of the
// first record that gives addresses.
func locateNAPTR(ctx context.Context, l locator, host string) ([]server, error) {
	recs, err := l.LookupNAPTR(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		tr, ok := naptrServices[strings.ToUpper(r.Service)]
		if !ok || !strings.EqualFold(r.Flags, "s") || r.Replacement == "" {
			continue
		}
		_, srvs, err := l.LookupSRV(ctx, "", "", r.Replacement)
		if err != nil {
			continue
		}
		if s := srvAddrs(ctx, l, srvs, tr); len(s) > 0 {
			return s, nil
		}
	}
	return nil, errNoServer
}

// lookupSRV looks up the SRV records of a host for one transport:
// _sip._udp, _sip._tcp or _sips._tcp.
func lookupSRV(ctx context.Context, l locator, host, transport string) ([]server, error) {
	service, proto := "sip", transport
	if transport == "tls" {
		service, proto = "sips", "tcp"
	}
	_, srvs, err := l.LookupSRV(ctx, service, proto, host)
	if err != nil {
		return nil, err
	}
	s := srvAddrs(ctx, l, srvs, transport)
	if len(s) == 0 {
		return nil, errNoServer
	}
	return s, nil
}

// srvAddrs resolves the targets of SRV records. The resolver gives the
// records in order of priority, and in random order by weight in one
// priority. A target "." tells that the service is not available.
func srvAddrs(ctx context.Context, l locator, srvs []*net.SRV, transport string) []server {
	var out []server
	for _, r := range srvs {
		target := strings.TrimSuffix(r.Target, ".")
		if target == "" {
			continue
		}
		s, err := lookupA(ctx, l, target, int(r.Port), transport)
		if err != nil {
			continue
		}
		out = append(out, s...)
		if len(out) >= maxServers {
			return out[:maxServers]
		}
	}
	return out
}

// lookupA resolves the A and AAAA records of a host.
//
//   - port: the port, or 0 for the default port of the transport.
func lookupA(ctx context.Context, l locator, host string, port int, transport string) ([]server, error) {
	addrs, err := l.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%s: %w", host, errNoServer)
	}
	p := uint16(portOr(port, transport))
	out := make([]server, 0, min(len(addrs), maxServers))
	for _, a := range addrs[:min(len(addrs), maxServers)] {
		out = append(out, server{transport: transport, addr: netip.AddrPortFrom(a.Unmap(), p)})
	}
	return out, nil
}

// orUDP returns the transport, or "udp" if it is empty.
func orUDP(transport string) string {
	if transport == "" {
		return "udp"
	}
	return transport
}

// portOr returns the port, or the default SIP port of the transport if
// it is 0.
func portOr(port int, transport string) int {
	switch {
	case port != 0:
		return port
	case transport == "tls":
		return 5061
	default:
		return 5060
	}
}

package webhook

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"syscall"
	"time"
)

// urlShape is the form of a receiver URL: http or https, a host, and
// no user name or password. post checks each URL with it before the
// request.
var urlShape = regexp.MustCompile(`^(?i:https?)://[^/?#@\s]+(?:[/?#]\S*)?$`)

// ErrBlockedAddr is the error of a connection to an address that the
// webhooks of the API must not use.
var ErrBlockedAddr = errors.New("the address of the receiver is not permitted")

// blockedNets are the networks that a webhook of the API cannot reach
// unless the "hooks_allow" list has them: this host, the link-local
// networks (with the metadata service of cloud servers), the private
// networks and the special networks.
var blockedNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("224.0.0.0/3"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

// AddrPolicy tells which addresses the webhooks of the API can reach.
// The zero value permits only public addresses.
type AddrPolicy struct {
	// Allow are networks that a webhook can reach although blockedNets
	// has them, for example 127.0.0.1/32 for n8n on the same host.
	Allow []netip.Prefix
}

// ParseAddrPolicy makes a policy from the "hooks_allow" list.
//
//   - allow: networks in CIDR form ("192.168.1.0/24") or single
//     addresses ("127.0.0.1").
func ParseAddrPolicy(allow []string) (AddrPolicy, error) {
	var p AddrPolicy
	for _, s := range allow {
		pfx, err := netip.ParsePrefix(s)
		if err != nil {
			a, aerr := netip.ParseAddr(s)
			if aerr != nil {
				return p, fmt.Errorf("hooks_allow %q: not a network or an address", s)
			}
			pfx = netip.PrefixFrom(a, a.BitLen())
		}
		p.Allow = append(p.Allow, pfx.Masked())
	}
	return p, nil
}

// Permits tells if a webhook can connect to an address.
//
//   - a: the address that the connection uses, after DNS.
func (p AddrPolicy) Permits(a netip.Addr) bool {
	a = a.Unmap()
	for _, n := range p.Allow {
		if n.Contains(a) {
			return true
		}
	}
	for _, n := range blockedNets {
		if n.Contains(a) {
			return false
		}
	}
	return true
}

// Client returns an HTTP client that connects only to the addresses
// that the policy permits. The check occurs on each connection, after
// DNS, so a DNS name or a redirect cannot get around it. The client
// does not use a proxy, because the proxy would make the connection to
// the receiver.
//
//   - timeout: the time of one request.
func (p AddrPolicy) Client(timeout time.Duration) *http.Client {
	d := &net.Dialer{
		Timeout: timeout,
		// Control runs after DNS, with the address of the connection.
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: %s", ErrBlockedAddr, address)
			}
			if !p.Permits(ap.Addr()) {
				return fmt.Errorf("%w: %s", ErrBlockedAddr, ap.Addr())
			}
			return nil
		},
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = d.DialContext
	return &http.Client{Timeout: timeout, Transport: tr}
}

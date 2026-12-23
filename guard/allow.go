package guard

import (
	"fmt"
	"net/netip"
)

// PrivateNets are the networks that an empty allow list permits: the
// private networks (RFC 1918 and RFC 4193) and the loopback addresses.
var PrivateNets = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "fc00::/7", "::1/128"}

// AllowList is a set of networks that can use a service, for example
// the phonebook files or the metrics.
type AllowList []netip.Prefix

// ParseAllow parses networks such as "192.168.1.0/24". An empty list
// gives PrivateNets.
//
//   - nets: the networks of the configuration.
func ParseAllow(nets []string) (AllowList, error) {
	if len(nets) == 0 {
		nets = PrivateNets
	}
	out := make(AllowList, 0, len(nets))
	for _, n := range nets {
		p, err := netip.ParsePrefix(n)
		if err != nil {
			return nil, fmt.Errorf("allow %q: %w", n, err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// Contains tells if an address is in one of the networks.
func (l AllowList) Contains(a netip.Addr) bool {
	a = a.Unmap()
	for _, n := range l {
		if n.Contains(a) {
			return true
		}
	}
	return false
}

// Remote tells if the address of an HTTP request (RemoteAddr,
// "ip:port") is in one of the networks.
func (l AllowList) Remote(remoteAddr string) bool {
	ap, err := netip.ParseAddrPort(remoteAddr)
	return err == nil && l.Contains(ap.Addr())
}

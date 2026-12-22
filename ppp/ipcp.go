package ppp

import "net/netip"

// The IPCP options that D-PBX knows (RFC 1332, RFC 1877).
const (
	ipcpAddress = 3
	ipcpDNS1    = 129
	ipcpDNS2    = 131
)

// ipcp is the IP Control Protocol of one link. It implements
// negotiator. A server gives the address of the peer and the DNS
// servers. A client asks for them.
type ipcp struct {
	l *Link

	local  netip.Addr // our address; on a client 0.0.0.0 until the server gives one
	remote netip.Addr // the address of the peer
	dns    [2]netip.Addr

	sendDNS [2]bool // a client asks for each DNS server until the server rejects it
}

// newIPCP makes the IPCP of a link from its configuration.
func newIPCP(l *Link) *ipcp {
	p := &ipcp{l: l, local: l.cfg.Local, remote: l.cfg.Remote, sendDNS: [2]bool{!l.server(), !l.server()}}
	p.local = orZero(p.local)
	copy(p.dns[:], l.cfg.DNS)
	return p
}

// addrOption returns an option with an IPv4 address.
func addrOption(typ byte, a netip.Addr) option {
	b := orZero(a).As4()
	return option{typ: typ, data: b[:]}
}

// optionAddr returns the IPv4 address of an option, and false if the
// option has no IPv4 address.
func optionAddr(o option) (netip.Addr, bool) {
	if len(o.data) != 4 {
		return netip.Addr{}, false
	}
	return netip.AddrFrom4([4]byte(o.data)), true
}

// request returns our address and, on a client, the DNS servers to ask
// for.
func (p *ipcp) request() []option {
	opts := []option{addrOption(ipcpAddress, p.local)}
	for i, typ := range [2]byte{ipcpDNS1, ipcpDNS2} {
		if p.sendDNS[i] {
			opts = append(opts, addrOption(typ, p.dns[i]))
		}
	}
	return opts
}

// orZero returns a, or 0.0.0.0 if a is not a valid IPv4 address.
func orZero(a netip.Addr) netip.Addr {
	if a = a.Unmap(); a.Is4() {
		return a
	}
	return netip.IPv4Unspecified()
}

// check examines the options of the peer. A server naks an address
// that is not the address that it gives, and gives its DNS servers. A
// client accepts the address of the server.
func (p *ipcp) check(opts []option) (byte, []option) {
	var naks, rejs []option
	for _, o := range opts {
		a, ok := optionAddr(o)
		switch {
		case !ok:
			rejs = append(rejs, o)
		case o.typ == ipcpAddress && p.l.server():
			if a != p.remote {
				naks = append(naks, addrOption(ipcpAddress, p.remote))
			}
		case o.typ == ipcpAddress:
			if a.IsUnspecified() {
				rejs = append(rejs, o) // a client cannot give the server an address
			}
		case (o.typ == ipcpDNS1 || o.typ == ipcpDNS2) && p.l.server():
			dns := p.dns[0]
			if o.typ == ipcpDNS2 {
				dns = p.dns[1]
			}
			switch {
			case !dns.IsValid():
				rejs = append(rejs, o)
			case a != dns:
				naks = append(naks, addrOption(o.typ, dns))
			}
		default:
			rejs = append(rejs, o) // VJ compression and all other options
		}
	}
	switch {
	case len(rejs) > 0:
		return codeConfRej, rejs
	case len(naks) > 0:
		return codeConfNak, naks
	}
	if !p.l.server() {
		for _, o := range opts {
			if o.typ == ipcpAddress {
				p.remote, _ = optionAddr(o)
			}
		}
	}
	return codeConfAck, opts
}

// nak takes the address and the DNS servers that a server gives. A
// server keeps its own address.
func (p *ipcp) nak(opts []option) {
	if p.l.server() {
		return
	}
	for _, o := range opts {
		a, ok := optionAddr(o)
		if !ok {
			continue
		}
		switch o.typ {
		case ipcpAddress:
			p.local = a
		case ipcpDNS1:
			p.dns[0] = a
		case ipcpDNS2:
			p.dns[1] = a
		}
	}
}

// reject stops the DNS options that the peer does not know.
func (p *ipcp) reject(opts []option) {
	for _, o := range opts {
		switch o.typ {
		case ipcpDNS1:
			p.sendDNS[0] = false
		case ipcpDNS2:
			p.sendDNS[1] = false
		}
	}
}

// up tells the link that IP can go through.
func (p *ipcp) up() { p.l.ipUp(p.local, p.remote) }

// down stops IP.
func (p *ipcp) down() { p.l.ipDown() }

// extra knows no other codes.
func (*ipcp) extra(control) bool { return false }

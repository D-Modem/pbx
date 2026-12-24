package portmap

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// pcp is a PCP client (RFC 6887) that sends MAP requests.
type pcp struct {
	gw     netip.AddrPort
	nonces map[Mapping][12]byte // the nonce of each mapping; a renewal sends the same nonce
	ext    netip.Addr           // the public address from the last MAP answer
}

func (p *pcp) name() string { return "pcp" }

// pcpResults are the result codes of RFC 6887 section 7.4.
var pcpResults = []string{"success", "unsupported version", "not authorized", "malformed request",
	"unsupported opcode", "unsupported option", "malformed option", "network failure",
	"no resources", "unsupported protocol", "user exceeded quota", "cannot provide external",
	"address mismatch", "excessive remote peers"}

// external returns the public address from the last MAP answer. PCP
// has no request for only the address.
func (p *pcp) external(context.Context) (netip.Addr, error) {
	if !p.ext.IsValid() {
		return netip.Addr{}, fmt.Errorf("pcp: no mapping yet")
	}
	return p.ext, nil
}

// localAddr returns the address of this machine on the route to the
// gateway. A UDP "dial" sends no packet.
func localAddr(gw netip.AddrPort) (netip.Addr, error) {
	conn, err := net.Dial("udp", gw.String())
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr(), nil
}

// add sends a MAP request (opcode 1) and returns the external port and
// the lifetime that the gateway gave.
func (p *pcp) add(ctx context.Context, m Mapping, life time.Duration) (Granted, error) {
	local, err := localAddr(p.gw)
	if err != nil {
		return Granted{}, err
	}
	nonce, ok := p.nonces[m]
	if !ok {
		rand.Read(nonce[:])
		p.nonces[m] = nonce
	}
	proto := byte(17)
	if m.Proto == "tcp" {
		proto = 6
	}
	req := make([]byte, 60)
	req[0], req[1] = 2, 1 // version 2, MAP
	binary.BigEndian.PutUint32(req[4:], uint32(life/time.Second))
	client := local.As16() // an IPv4 address as ::ffff:a.b.c.d
	copy(req[8:24], client[:])
	copy(req[24:36], nonce[:])
	req[36] = proto
	binary.BigEndian.PutUint16(req[40:], m.Internal)
	binary.BigEndian.PutUint16(req[42:], m.External)
	any4 := netip.IPv4Unspecified().As16() // no suggested external address
	copy(req[44:60], any4[:])
	res, err := exchangeUDP(ctx, p.gw, req, func(b []byte) bool {
		if len(b) >= 4 && b[0] == 0 && b[1] == 128 {
			return true // a NAT-PMP gateway: "unsupported version"
		}
		return len(b) >= 60 && b[0] == 2 && b[1] == 0x81 && bytes.Equal(b[24:36], nonce[:])
	})
	if err != nil {
		return Granted{}, err
	}
	if res[0] == 0 {
		return Granted{}, fmt.Errorf("pcp: %w", errUnsupportedVersion)
	}
	if code := res[3]; code != 0 {
		text := "unknown result"
		if int(code) < len(pcpResults) {
			text = pcpResults[code]
		}
		return Granted{}, fmt.Errorf("pcp: %d %s", code, text)
	}
	p.ext = netip.AddrFrom16([16]byte(res[44:60])).Unmap()
	return Granted{
		External: binary.BigEndian.Uint16(res[42:]),
		Lifetime: time.Duration(binary.BigEndian.Uint32(res[4:])) * time.Second,
	}, nil
}

// remove sends a MAP request with lifetime 0.
func (p *pcp) remove(ctx context.Context, m Mapping) error {
	_, err := p.add(ctx, m, 0)
	delete(p.nonces, m)
	return err
}

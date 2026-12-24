package portmap

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// natpmpPort is the UDP port of NAT-PMP and PCP on the gateway. Tests
// replace it.
var natpmpPort uint16 = 5351

// exchangeUDP sends req to the gateway and returns the first answer
// that check accepts. It sends again after 250 ms, and then after twice
// the last wait, 4 times in all (RFC 6886 section 3.1).
//
//   - gw: the address and port of the gateway.
//   - check: tells if a packet is the answer.
func exchangeUDP(ctx context.Context, gw netip.AddrPort, req []byte, check func([]byte) bool) ([]byte, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", gw.String())
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	buf := make([]byte, 1100)
	wait := 250 * time.Millisecond
	for range 4 {
		if _, err := conn.Write(req); err != nil {
			return nil, err
		}
		dl := time.Now().Add(wait)
		if cd, ok := ctx.Deadline(); ok && cd.Before(dl) {
			dl = cd
		}
		conn.SetReadDeadline(dl)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				break // a timeout: send again
			}
			if check(buf[:n]) {
				return append([]byte(nil), buf[:n]...), nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		wait *= 2
	}
	return nil, fmt.Errorf("%s: no answer", gw)
}

// natPMP is a NAT-PMP client (RFC 6886).
type natPMP struct {
	gw netip.AddrPort
}

func (n *natPMP) name() string { return "natpmp" }

// natpmpResults are the result codes of RFC 6886 section 3.5.
var natpmpResults = []string{"success", "unsupported version", "not authorized or refused",
	"network failure", "out of resources", "unsupported opcode"}

// natpmpError returns the error of a result code, or nil for success.
func natpmpError(code uint16) error {
	if code == 0 {
		return nil
	}
	text := "unknown result"
	if int(code) < len(natpmpResults) {
		text = natpmpResults[code]
	}
	return fmt.Errorf("nat-pmp: %d %s", code, text)
}

// external asks for the public address of the gateway (opcode 0).
func (n *natPMP) external(ctx context.Context) (netip.Addr, error) {
	res, err := exchangeUDP(ctx, n.gw, []byte{0, 0}, func(b []byte) bool {
		return len(b) >= 12 && b[0] == 0 && b[1] == 128
	})
	if err != nil {
		return netip.Addr{}, err
	}
	if err := natpmpError(binary.BigEndian.Uint16(res[2:])); err != nil {
		return netip.Addr{}, err
	}
	return netip.AddrFrom4([4]byte(res[8:12])), nil
}

// add maps a port (opcode 1 for UDP, 2 for TCP). It returns the
// external port and the lifetime that the gateway gave.
func (n *natPMP) add(ctx context.Context, m Mapping, life time.Duration) (Granted, error) {
	op := byte(1)
	if m.Proto == "tcp" {
		op = 2
	}
	req := make([]byte, 12)
	req[1] = op
	binary.BigEndian.PutUint16(req[4:], m.Internal)
	binary.BigEndian.PutUint16(req[6:], m.External)
	binary.BigEndian.PutUint32(req[8:], uint32(life/time.Second))
	res, err := exchangeUDP(ctx, n.gw, req, func(b []byte) bool {
		return len(b) >= 16 && b[0] == 0 && b[1] == 128+op && binary.BigEndian.Uint16(b[8:]) == m.Internal
	})
	if err != nil {
		return Granted{}, err
	}
	if err := natpmpError(binary.BigEndian.Uint16(res[2:])); err != nil {
		return Granted{}, err
	}
	return Granted{
		External: binary.BigEndian.Uint16(res[10:]),
		Lifetime: time.Duration(binary.BigEndian.Uint32(res[12:])) * time.Second,
	}, nil
}

// remove removes a mapping: a request with lifetime 0.
func (n *natPMP) remove(ctx context.Context, m Mapping) error {
	m.External = 0
	_, err := n.add(ctx, m, 0)
	return err
}

// errUnsupportedVersion tells that the gateway does not know the
// protocol version: a NAT-PMP gateway that gets a PCP request.
var errUnsupportedVersion = errors.New("unsupported version")

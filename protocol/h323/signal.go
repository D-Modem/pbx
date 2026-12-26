package h323

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/netip"

	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/per"
)

// Port is the TCP port of the H.225.0 call signals.
const Port = 1720

// uuDiscriminator is the protocol discriminator of the user-user
// element in H.225.0 (X.208 and X.209 coded user information).
const uuDiscriminator = 0x05

// maxTPKT is the largest TPKT packet.
const maxTPKT = 65535

// ReadTPKT reads one TPKT packet (RFC 1006) and gives its payload.
//
//   - r: the stream.
func ReadTPKT(r *bufio.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[0] != 3 {
		return nil, fmt.Errorf("h323: TPKT version %d", hdr[0])
	}
	n := int(hdr[2])<<8 | int(hdr[3])
	if n < 4 {
		return nil, errors.New("h323: short TPKT")
	}
	b := make([]byte, n-4)
	_, err := io.ReadFull(r, b)
	return b, err
}

// AppendTPKT appends a TPKT packet with the payload.
//
//   - b: the buffer.
//   - payload: the payload, at most 65531 octets.
func AppendTPKT(b, payload []byte) ([]byte, error) {
	n := len(payload) + 4
	if n > maxTPKT {
		return b, errors.New("h323: TPKT payload is too long")
	}
	b = append(b, 3, 0, byte(n>>8), byte(n))
	return append(b, payload...), nil
}

// Signal is one H.225.0 call signal message: the Q.931 message and its
// user information.
type Signal struct {
	Q931 q931.Message
	UI   UserInformation
}

// ParseSignal decodes a call signal message.
//
//   - b: the payload of a TPKT packet.
func ParseSignal(b []byte) (*Signal, error) {
	m, err := q931.DecodeH225(b)
	if err != nil {
		return nil, err
	}
	s := &Signal{Q931: m}
	uu := m.Get(q931.IEUserUser)
	if len(uu) < 2 || uu[0] != uuDiscriminator {
		return nil, fmt.Errorf("h323: %v has no H.225.0 user information", m.Type)
	}
	if err := per.Unmarshal(uu[1:], &s.UI); err != nil {
		return nil, fmt.Errorf("h323: %v: %w", m.Type, err)
	}
	return s, nil
}

// Marshal encodes the message. It adds the user-user element after
// the elements of the Q.931 message.
func (s *Signal) Marshal() ([]byte, error) {
	ui, err := per.Marshal(&s.UI)
	if err != nil {
		return nil, err
	}
	m := s.Q931
	m.H225, m.CRLen = true, 2
	m.IEs = append(m.IEs[:len(m.IEs):len(m.IEs)], q931.IE{ID: q931.IEUserUser, Data: append([]byte{uuDiscriminator}, ui...)})
	return m.Append(nil), nil
}

// IPAddr makes an H.225.0 transport address. IPv4 addresses use the
// ipAddress alternative and IPv6 addresses use ip6Address.
//
//   - a: the address and port.
func IPAddr(a netip.AddrPort) *TransportAddress {
	ip := a.Addr().Unmap()
	if ip.Is4() {
		b := ip.As4()
		return &TransportAddress{IP: &IPAddress{IP: b[:], Port: int(a.Port())}}
	}
	b := ip.As16()
	return &TransportAddress{IP6: &IP6Address{IP: b[:], Port: int(a.Port())}}
}

// AddrPort gives the IP address and port of a transport address, or
// an invalid value for other kinds.
func (t *TransportAddress) AddrPort() netip.AddrPort {
	switch {
	case t == nil:
	case t.IP != nil:
		if a, ok := netip.AddrFromSlice(t.IP.IP); ok {
			return netip.AddrPortFrom(a, uint16(t.IP.Port))
		}
	case t.IP6 != nil:
		if a, ok := netip.AddrFromSlice(t.IP6.IP); ok {
			return netip.AddrPortFrom(a, uint16(t.IP6.Port))
		}
	}
	return netip.AddrPort{}
}

// MediaAddr makes an H.245 unicast address.
//
//   - a: the address and port.
func MediaAddr(a netip.AddrPort) *Address {
	ip := a.Addr().Unmap()
	if ip.Is4() {
		b := ip.As4()
		return &Address{Unicast: &UnicastAddress{IP: &IPAddress245{Network: b[:], Port: int(a.Port())}}}
	}
	b := ip.As16()
	return &Address{Unicast: &UnicastAddress{IP6: &IPAddress245v6{Network: b[:], Port: int(a.Port())}}}
}

// AddrPort gives the IP address and port of an H.245 address, or an
// invalid value for other kinds.
func (a *Address) AddrPort() netip.AddrPort {
	if a == nil || a.Unicast == nil {
		return netip.AddrPort{}
	}
	u := a.Unicast
	switch {
	case u.IP != nil:
		if ip, ok := netip.AddrFromSlice(u.IP.Network); ok {
			return netip.AddrPortFrom(ip, uint16(u.IP.Port))
		}
	case u.IP6 != nil:
		if ip, ok := netip.AddrFromSlice(u.IP6.Network); ok {
			return netip.AddrPortFrom(ip, uint16(u.IP6.Port))
		}
	}
	return netip.AddrPort{}
}

// String gives the text of an alias address: the digits, the H.323 ID,
// the URL, the e-mail address or the party number.
func (a AliasAddress) String() string {
	switch {
	case a.DialedDigits != nil:
		return *a.DialedDigits
	case a.H323ID != nil:
		return *a.H323ID
	case a.URL != nil:
		return *a.URL
	case a.Email != nil:
		return *a.Email
	case a.PartyNumber != nil:
		p := a.PartyNumber
		switch {
		case p.E164 != nil:
			return p.E164.Digits
		case p.Private != nil:
			return p.Private.Digits
		case p.Data != nil:
			return *p.Data
		case p.Telex != nil:
			return *p.Telex
		case p.National != nil:
			return *p.National
		}
	}
	return ""
}

// Digits makes a dialedDigits alias, or an h323-ID alias when s has
// other characters.
//
//   - s: the number or name.
func Digits(s string) AliasAddress {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r == '#' || r == '*' || r == ',') {
			return AliasAddress{H323ID: &s}
		}
	}
	return AliasAddress{DialedDigits: &s}
}

// FastStart gives the decoded proposals of a fastStart list. Proposals
// that do not decode are left out.
//
//   - list: the encoded OpenLogicalChannel structures.
func FastStart(list [][]byte) []OpenLogicalChannel {
	var out []OpenLogicalChannel
	for _, b := range list {
		var olc OpenLogicalChannel
		if per.Unmarshal(b, &olc) == nil {
			out = append(out, olc)
		}
	}
	return out
}

// Package radius is a small RADIUS server: authentication with PAP (RFC
// 2865), accounting (RFC 2866) and Disconnect-Request (RFC 5176). It
// requires the Message-Authenticator attribute (RFC 3579) in each
// Access-Request and adds it to each response, as the protection against
// the forged responses of CVE-2024-3596 (BlastRADIUS) recommends.
//
// RADIUS specifies MD5 for its authenticators. The package uses MD5 only
// for that, because the protocol needs it.
package radius

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
)

// Packet codes.
const (
	CodeAccessRequest      = 1
	CodeAccessAccept       = 2
	CodeAccessReject       = 3
	CodeAccountingRequest  = 4
	CodeAccountingResponse = 5
	CodeDisconnectRequest  = 40
	CodeDisconnectACK      = 41
	CodeDisconnectNAK      = 42
)

// Attribute types.
const (
	AttrUserName             = 1
	AttrUserPassword         = 2
	AttrCHAPPassword         = 3
	AttrNASIPAddress         = 4
	AttrFramedProtocol       = 7
	AttrFramedIPAddress      = 8
	AttrReplyMessage         = 18
	AttrSessionTimeout       = 27
	AttrCallingStationID     = 31
	AttrNASIdentifier        = 32
	AttrAcctStatusType       = 40
	AttrAcctInputOctets      = 42
	AttrAcctOutputOctets     = 43
	AttrAcctSessionID        = 44
	AttrAcctSessionTime      = 46
	AttrAcctInputGigawords   = 52
	AttrAcctOutputGigawords  = 53
	AttrConnectInfo          = 77
	AttrMessageAuthenticator = 80
)

// Values of Acct-Status-Type.
const (
	AcctStart   = 1
	AcctStop    = 2
	AcctInterim = 3
	AcctOn      = 7
	AcctOff     = 8
)

// The limits of the packet format.
const (
	headerLen = 20
	maxLen    = 4096
	maxAttr   = 253 // the most bytes in one attribute value
)

// ErrFormat tells that a packet is not a valid RADIUS packet.
var ErrFormat = errors.New("radius: the packet is not valid")

// Attr is one attribute.
type Attr struct {
	Type  byte
	Value []byte
}

// Packet is a RADIUS packet.
type Packet struct {
	Code          byte
	ID            byte
	Authenticator [16]byte
	Attrs         []Attr
}

// Parse decodes a packet. The attributes refer to b.
//
//   - b: the bytes of one UDP datagram.
func Parse(b []byte) (*Packet, error) {
	if len(b) < headerLen {
		return nil, ErrFormat
	}
	n := int(binary.BigEndian.Uint16(b[2:4]))
	if n < headerLen || n > maxLen || n > len(b) {
		return nil, ErrFormat
	}
	p := &Packet{Code: b[0], ID: b[1]}
	copy(p.Authenticator[:], b[4:20])
	for rest := b[headerLen:n]; len(rest) > 0; {
		if len(rest) < 2 || rest[1] < 2 || int(rest[1]) > len(rest) {
			return nil, ErrFormat
		}
		p.Attrs = append(p.Attrs, Attr{Type: rest[0], Value: rest[2:rest[1]]})
		rest = rest[rest[1]:]
	}
	return p, nil
}

// Get returns the value of the first attribute of a type.
func (p *Packet) Get(t byte) ([]byte, bool) {
	for _, a := range p.Attrs {
		if a.Type == t {
			return a.Value, true
		}
	}
	return nil, false
}

// String returns the first attribute of a type as text, or "".
func (p *Packet) String(t byte) string {
	v, _ := p.Get(t)
	return string(v)
}

// Uint32 returns the first attribute of a type as a number.
func (p *Packet) Uint32(t byte) (uint32, bool) {
	v, ok := p.Get(t)
	if !ok || len(v) != 4 {
		return 0, false
	}
	return binary.BigEndian.Uint32(v), true
}

// Addr returns the first attribute of a type as an IPv4 address.
func (p *Packet) Addr(t byte) (netip.Addr, bool) {
	v, ok := p.Get(t)
	if !ok || len(v) != 4 {
		return netip.Addr{}, false
	}
	return netip.AddrFrom4([4]byte(v)), true
}

// Add adds an attribute.
func (p *Packet) Add(t byte, v []byte) { p.Attrs = append(p.Attrs, Attr{Type: t, Value: v}) }

// AddString adds a text attribute.
func (p *Packet) AddString(t byte, s string) { p.Add(t, []byte(s)) }

// AddUint32 adds a number attribute.
func (p *Packet) AddUint32(t byte, n uint32) { p.Add(t, binary.BigEndian.AppendUint32(nil, n)) }

// Response returns an empty response to a request: the same ID, and the
// authenticator of the request, which Encode needs.
//
//   - code: the code of the response.
func (p *Packet) Response(code byte) *Packet {
	return &Packet{Code: code, ID: p.ID, Authenticator: p.Authenticator}
}

// marshal encodes the packet as it is, and returns the offset of the
// value of the Message-Authenticator attribute, or -1.
func (p *Packet) marshal() ([]byte, int, error) {
	b := make([]byte, headerLen, 64)
	b[0], b[1] = p.Code, p.ID
	copy(b[4:20], p.Authenticator[:])
	ma := -1
	for _, a := range p.Attrs {
		if len(a.Value) > maxAttr {
			return nil, 0, fmt.Errorf("radius: attribute %d has %d bytes", a.Type, len(a.Value))
		}
		if a.Type == AttrMessageAuthenticator {
			ma = len(b) + 2
		}
		b = append(b, a.Type, byte(len(a.Value)+2))
		b = append(b, a.Value...)
	}
	if len(b) > maxLen {
		return nil, 0, fmt.Errorf("radius: the packet has %d bytes", len(b))
	}
	binary.BigEndian.PutUint16(b[2:4], uint16(len(b)))
	return b, ma, nil
}

// signMA puts a Message-Authenticator attribute first, encodes the
// packet with the authenticator field as it is, and sets the attribute
// to the HMAC-MD5 of the packet.
func (p *Packet) signMA(secret []byte) ([]byte, error) {
	attrs := make([]Attr, 0, len(p.Attrs)+1)
	attrs = append(attrs, Attr{Type: AttrMessageAuthenticator, Value: make([]byte, 16)})
	for _, a := range p.Attrs {
		if a.Type != AttrMessageAuthenticator {
			attrs = append(attrs, a)
		}
	}
	p.Attrs = attrs
	b, ma, err := p.marshal()
	if err != nil {
		return nil, err
	}
	m := hmac.New(md5.New, secret)
	m.Write(b)
	copy(b[ma:ma+16], m.Sum(nil))
	copy(p.Attrs[0].Value, b[ma:ma+16])
	return b, nil
}

// sum returns the MD5 of the packet bytes with auth in the
// authenticator field, followed by the secret.
func sum(b []byte, auth *[16]byte, secret []byte) [16]byte {
	h := md5.New()
	h.Write(b[:4])
	h.Write(auth[:])
	h.Write(b[headerLen:])
	h.Write(secret)
	return [16]byte(h.Sum(nil))
}

// EncodeResponse encodes a response that Response made: it adds the
// Message-Authenticator and sets the Response Authenticator.
//
//   - secret: the shared secret of the client.
func (p *Packet) EncodeResponse(secret []byte) ([]byte, error) {
	reqAuth := p.Authenticator
	b, err := p.signMA(secret)
	if err != nil {
		return nil, err
	}
	auth := sum(b, &reqAuth, secret)
	copy(b[4:20], auth[:])
	return b, nil
}

// EncodeRequest encodes an Accounting-Request or a Disconnect-Request:
// the Request Authenticator is the MD5 of the packet with a zero
// authenticator field and the secret. A Disconnect-Request also gets a
// Message-Authenticator.
//
//   - secret: the shared secret.
func (p *Packet) EncodeRequest(secret []byte) ([]byte, error) {
	p.Authenticator = [16]byte{}
	var b []byte
	var err error
	if p.Code == CodeDisconnectRequest {
		b, err = p.signMA(secret)
	} else {
		b, _, err = p.marshal()
	}
	if err != nil {
		return nil, err
	}
	p.Authenticator = sum(b, &[16]byte{}, secret)
	copy(b[4:20], p.Authenticator[:])
	return b, nil
}

// EncodeAccessRequest encodes an Access-Request with a random
// authenticator and a Message-Authenticator. The User-Password value,
// if any, must be the clear password: the encoded packet has it hidden,
// and p keeps it clear.
//
//   - secret: the shared secret.
func (p *Packet) EncodeAccessRequest(secret []byte) ([]byte, error) {
	rand.Read(p.Authenticator[:])
	q := *p
	q.Attrs = make([]Attr, len(p.Attrs))
	for i, a := range p.Attrs {
		if a.Type == AttrUserPassword {
			a.Value = hidePassword(a.Value, secret, p.Authenticator[:])
		}
		q.Attrs[i] = a
	}
	return q.signMA(secret)
}

// maOffset returns the offset of the value of the first
// Message-Authenticator attribute in a valid packet, or -1.
func maOffset(raw []byte) int {
	n := int(binary.BigEndian.Uint16(raw[2:4]))
	for i := headerLen; i+2 <= n && raw[i+1] >= 2; i += int(raw[i+1]) {
		if raw[i] == AttrMessageAuthenticator && raw[i+1] == 18 {
			return i + 2
		}
	}
	return -1
}

// checkMA tells if the raw packet has a correct Message-Authenticator,
// computed with auth in the authenticator field.
func checkMA(raw []byte, auth *[16]byte, secret []byte) bool {
	if _, err := Parse(raw); err != nil {
		return false
	}
	off := maOffset(raw)
	if off < 0 {
		return false
	}
	n := int(binary.BigEndian.Uint16(raw[2:4]))
	b := bytes.Clone(raw[:n])
	copy(b[4:20], auth[:])
	clear(b[off : off+16])
	m := hmac.New(md5.New, secret)
	m.Write(b)
	return hmac.Equal(m.Sum(nil), raw[off:off+16])
}

// VerifyAccessRequest tells if an Access-Request has a correct
// Message-Authenticator.
//
//   - raw: the packet bytes.
//   - secret: the shared secret of the client.
func VerifyAccessRequest(raw []byte, secret []byte) bool {
	if len(raw) < headerLen {
		return false
	}
	auth := [16]byte(raw[4:20])
	return checkMA(raw, &auth, secret)
}

// VerifyRequest tells if an Accounting-Request (or a Disconnect-Request)
// has a correct Request Authenticator.
//
//   - raw: the packet bytes.
//   - secret: the shared secret.
func VerifyRequest(raw []byte, secret []byte) bool {
	if len(raw) < headerLen {
		return false
	}
	n := int(binary.BigEndian.Uint16(raw[2:4]))
	if n < headerLen || n > len(raw) {
		return false
	}
	want := sum(raw[:n], &[16]byte{}, secret)
	return hmac.Equal(want[:], raw[4:20])
}

// VerifyResponse tells if a response has a correct Response
// Authenticator, and a correct Message-Authenticator if it has one.
//
//   - raw: the response bytes.
//   - reqAuth: the authenticator of the request.
//   - secret: the shared secret.
func VerifyResponse(raw []byte, reqAuth [16]byte, secret []byte) bool {
	if len(raw) < headerLen {
		return false
	}
	n := int(binary.BigEndian.Uint16(raw[2:4]))
	if n < headerLen || n > len(raw) {
		return false
	}
	want := sum(raw[:n], &reqAuth, secret)
	if !hmac.Equal(want[:], raw[4:20]) {
		return false
	}
	if maOffset(raw) >= 0 {
		return checkMA(raw, &reqAuth, secret)
	}
	return true
}

// hidePassword hides a User-Password value (RFC 2865, section 5.2).
func hidePassword(pw, secret, auth []byte) []byte {
	n := (len(pw) + 15) / 16 * 16
	if n == 0 {
		n = 16
	}
	out := make([]byte, n)
	copy(out, pw)
	prev := auth
	for i := 0; i < n; i += 16 {
		h := md5.New()
		h.Write(secret)
		h.Write(prev)
		b := h.Sum(nil)
		for j := range 16 {
			out[i+j] ^= b[j]
		}
		prev = out[i : i+16]
	}
	return out
}

// Password returns the clear User-Password of an Access-Request.
//
//   - secret: the shared secret of the client.
func (p *Packet) Password(secret []byte) (string, error) {
	v, ok := p.Get(AttrUserPassword)
	if !ok || len(v) < 16 || len(v) > 128 || len(v)%16 != 0 {
		return "", ErrFormat
	}
	out := make([]byte, len(v))
	prev := p.Authenticator[:]
	for i := 0; i < len(v); i += 16 {
		h := md5.New()
		h.Write(secret)
		h.Write(prev)
		b := h.Sum(nil)
		for j := range 16 {
			out[i+j] = v[i+j] ^ b[j]
		}
		prev = v[i : i+16]
	}
	return string(bytes.TrimRight(out, "\x00")), nil
}

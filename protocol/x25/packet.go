// Package x25 is the packet layer of X.25 (ITU-T X.25 section 5 to 7),
// modulo 8, over XOT: X.25 over TCP (RFC 1613). One TCP connection
// carries one virtual call. The PAD of D-PBX (service/pad) uses it to
// connect a dial-up caller to an X.25 host.
package x25

import (
	"errors"
	"fmt"
	"strings"
)

// The packet types (the third octet). A data packet has bit 1 at 0,
// and RR and RNR carry P(R) in bits 8 to 6.
const (
	typeCallRequest   byte = 0x0b // also the incoming call
	typeCallAccepted  byte = 0x0f // also the call connected
	typeClearRequest  byte = 0x13 // also the clear indication
	typeClearConfirm  byte = 0x17
	typeInterrupt     byte = 0x23
	typeInterruptConf byte = 0x27
	typeResetRequest  byte = 0x1b // also the reset indication
	typeResetConfirm  byte = 0x1f
	typeRestartReq    byte = 0xfb // also the restart indication
	typeRestartConf   byte = 0xff
	typeDiagnostic    byte = 0xf1
	typeRR            byte = 0x01 // with P(R) << 5
	typeRNR           byte = 0x05 // with P(R) << 5
)

// gfiModulo8 is the general format identifier of a modulo 8 packet:
// bits 6 and 5 at 01.
const gfiModulo8 byte = 0x10

// The facilities that a call request offers (X.25 section 7).
const (
	facPacketSize byte = 0x42 // two octets: log2 of the size, called then calling direction
	facWindow     byte = 0x43 // two octets: the window size, called then calling direction
)

// ErrFormat tells that a packet is too short or has a bad field.
var ErrFormat = errors.New("x25: bad packet")

// packet is one X.25 packet of one logical channel.
type packet struct {
	q, d bool   // the Q and D bits of the GFI
	lcn  uint16 // the logical channel number: 12 bits
	typ  byte   // the packet type; for data, the third octet
	body []byte // the octets after the type
}

// encode returns the octets of the packet.
func (p packet) encode() []byte {
	gfi := gfiModulo8
	if p.q {
		gfi |= 0x80
	}
	if p.d {
		gfi |= 0x40
	}
	b := make([]byte, 0, 3+len(p.body))
	b = append(b, gfi|byte(p.lcn>>8&0x0f), byte(p.lcn), p.typ)
	return append(b, p.body...)
}

// decode reads one packet.
//
//   - b: the octets of the packet; the packet refers to them.
func decode(b []byte) (packet, error) {
	if len(b) < 3 {
		return packet{}, fmt.Errorf("%w: %d octets", ErrFormat, len(b))
	}
	if b[0]&0x30 != gfiModulo8 {
		return packet{}, fmt.Errorf("%w: GFI 0x%x is not modulo 8", ErrFormat, b[0]>>4)
	}
	return packet{q: b[0]&0x80 != 0, d: b[0]&0x40 != 0, lcn: uint16(b[0]&0x0f)<<8 | uint16(b[1]), typ: b[2], body: b[3:]}, nil
}

// isData tells if the packet is a data packet.
func (p packet) isData() bool { return p.typ&0x01 == 0 }

// dataFields returns P(R), the M bit and P(S) of a data packet.
func (p packet) dataFields() (pr byte, more bool, ps byte) {
	return p.typ >> 5, p.typ&0x10 != 0, p.typ >> 1 & 0x07
}

// dataType returns the third octet of a data packet.
func dataType(pr byte, more bool, ps byte) byte {
	t := pr<<5 | ps<<1
	if more {
		t |= 0x10
	}
	return t
}

// flowType returns RR or RNR with P(R), and tells if the packet is one.
func (p packet) flow() (pr byte, ready, ok bool) {
	switch p.typ & 0x1f {
	case typeRR:
		return p.typ >> 5, true, true
	case typeRNR:
		return p.typ >> 5, false, true
	}
	return 0, false, false
}

// Address is an X.121 address: up to 15 decimal digits.
type Address string

// Valid tells if the address has only digits, and 15 at most.
func (a Address) Valid() bool {
	return len(a) <= 15 && strings.Trim(string(a), "0123456789") == ""
}

// appendAddresses encodes the address block of a call request: the
// lengths, then the called and the calling digits in BCD.
func appendAddresses(b []byte, called, calling Address) []byte {
	b = append(b, byte(len(calling))<<4|byte(len(called)))
	digits := string(called) + string(calling)
	for i := 0; i < len(digits); i += 2 {
		v := (digits[i] - '0') << 4
		if i+1 < len(digits) {
			v |= digits[i+1] - '0'
		}
		b = append(b, v)
	}
	return b
}

// parseAddresses reads the address block at the start of b. It returns
// the addresses and the octets after the block.
func parseAddresses(b []byte) (called, calling Address, rest []byte, err error) {
	if len(b) < 1 {
		return "", "", nil, ErrFormat
	}
	nCalled, nCalling := int(b[0]&0x0f), int(b[0]>>4)
	n := (nCalled + nCalling + 1) / 2
	if len(b) < 1+n {
		return "", "", nil, fmt.Errorf("%w: short address block", ErrFormat)
	}
	var d strings.Builder
	for _, v := range b[1 : 1+n] {
		hi, lo := v>>4, v&0x0f
		if hi > 9 || lo > 9 {
			return "", "", nil, fmt.Errorf("%w: address digit is not decimal", ErrFormat)
		}
		d.WriteByte('0' + hi)
		d.WriteByte('0' + lo)
	}
	s := d.String()
	return Address(s[:nCalled]), Address(s[nCalled : nCalled+nCalling]), b[1+n:], nil
}

// CallRequest is the content of a call request or an incoming call.
type CallRequest struct {
	Called, Calling Address
	PacketSize      int    // 16 to 4096; 0 for the default, 128
	Window          int    // 1 to 7; 0 for the default, 2
	UserData        []byte // the call user data; for a PAD call, 01 00 00 00 and the text
}

// encode returns the body of the call request packet.
func (c CallRequest) encode() []byte {
	b := appendAddresses(nil, c.Called, c.Calling)
	var fac []byte
	if c.PacketSize != 0 && c.PacketSize != DefaultPacketSize {
		l := log2(c.PacketSize)
		fac = append(fac, facPacketSize, l, l)
	}
	if c.Window != 0 && c.Window != DefaultWindow {
		fac = append(fac, facWindow, byte(c.Window), byte(c.Window))
	}
	b = append(b, byte(len(fac)))
	b = append(b, fac...)
	return append(b, c.UserData...)
}

// parseCallRequest reads the body of a call request.
func parseCallRequest(b []byte) (CallRequest, error) {
	called, calling, rest, err := parseAddresses(b)
	if err != nil {
		return CallRequest{}, err
	}
	c := CallRequest{Called: called, Calling: calling}
	if len(rest) == 0 {
		return c, nil
	}
	n := int(rest[0])
	if len(rest) < 1+n {
		return CallRequest{}, fmt.Errorf("%w: short facilities", ErrFormat)
	}
	c.PacketSize, c.Window = parseFacilities(rest[1:1+n], c.PacketSize, c.Window)
	c.UserData = rest[1+n:]
	return c, nil
}

// parseFacilities reads the packet size and the window from a
// facility field, and keeps the other facilities out.
//
//   - f: the facility field.
//   - size, window: the values before the field.
func parseFacilities(f []byte, size, window int) (int, int) {
	for i := 0; i < len(f); {
		code := f[i]
		// The two high bits of the code give the length of the
		// parameter (X.25 section 7.1): 1, 2, 3 octets, or a length
		// octet.
		var n int
		switch code >> 6 {
		case 0:
			n = 1
		case 1:
			n = 2
		case 2:
			n = 3
		default:
			if i+1 >= len(f) {
				return size, window
			}
			n = 1 + int(f[i+1])
		}
		if i+1+n > len(f) {
			return size, window
		}
		p := f[i+1 : i+1+n]
		switch code {
		case facPacketSize:
			if p[0] >= 4 && p[0] <= 12 {
				size = 1 << p[0]
			}
		case facWindow:
			if p[0] >= 1 && p[0] <= 7 {
				window = int(p[0])
			}
		}
		i += 1 + n
	}
	return size, window
}

// log2 returns the base 2 logarithm of a packet size.
func log2(n int) byte {
	var l byte
	for n > 1 {
		n >>= 1
		l++
	}
	return l
}

// The defaults of a call with no facilities (X.25 section 7.2.2).
const (
	DefaultPacketSize = 128
	DefaultWindow     = 2
)

// PADUserData is the protocol identifier of a PAD call in the call user
// data (X.29): 01 00 00 00.
var PADUserData = []byte{0x01, 0x00, 0x00, 0x00}

// ClearError is the end of a call by a clear indication.
type ClearError struct {
	Cause, Diagnostic byte
}

// Error returns the cause and the diagnostic as numbers and text.
func (e *ClearError) Error() string {
	return fmt.Sprintf("x25: call cleared: %s (cause %d, diagnostic %d)", CauseText(e.Cause), e.Cause, e.Diagnostic)
}

// The clearing causes of X.25 table 5-5 that the PAD shows.
var causes = map[byte]string{
	0x00: "DTE originated",
	0x01: "number busy",
	0x03: "invalid facility request",
	0x05: "network congestion",
	0x09: "out of order",
	0x0b: "access barred",
	0x0d: "not obtainable",
	0x11: "remote procedure error",
	0x13: "local procedure error",
	0x15: "RPOA out of order",
	0x19: "reverse charging acceptance not subscribed",
	0x21: "incompatible destination",
	0x29: "fast select acceptance not subscribed",
	0x39: "ship absent",
}

// CauseText returns the name of a clearing cause.
func CauseText(cause byte) string {
	if cause&0x80 != 0 {
		return "DTE originated"
	}
	if s, ok := causes[cause]; ok {
		return s
	}
	return "unknown cause"
}

// The X.28 names of the clearing causes (X.28 table 5), for the service
// signal "CLR xxx".
var causeMnemonics = map[byte]string{
	0x00: "DTE", 0x01: "OCC", 0x03: "INV", 0x05: "NC", 0x09: "DER",
	0x0b: "NA", 0x0d: "NP", 0x11: "RPE", 0x13: "ERR", 0x21: "ID",
}

// CauseMnemonic returns the X.28 name of a clearing cause, for example
// "OCC" for number busy.
func CauseMnemonic(cause byte) string {
	if cause&0x80 != 0 {
		return "DTE"
	}
	if s, ok := causeMnemonics[cause]; ok {
		return s
	}
	return "ERR"
}

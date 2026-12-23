package ppp

import (
	"encoding/binary"
	"errors"
)

// The PPP protocol numbers that D-PBX uses.
const (
	ProtoIPv4  uint16 = 0x0021
	ProtoIPCP  uint16 = 0x8021
	ProtoLCP   uint16 = 0xc021
	ProtoPAP   uint16 = 0xc023
	ProtoCHAP  uint16 = 0xc223
	ProtoIPv6  uint16 = 0x0057
	ProtoIPV6C uint16 = 0x8057
	ProtoCCP   uint16 = 0x80fd
)

// The codes of the control protocols (RFC 1661 section 5).
const (
	codeConfReq   = 1
	codeConfAck   = 2
	codeConfNak   = 3
	codeConfRej   = 4
	codeTermReq   = 5
	codeTermAck   = 6
	codeCodeRej   = 7
	codeProtoRej  = 8 // LCP only
	codeEchoReq   = 9 // LCP only
	codeEchoReply = 10
	codeDiscard   = 11
)

// errShort tells that a packet is shorter than its header or its
// length field.
var errShort = errors.New("ppp: short packet")

// splitFrame returns the protocol and the information field of a frame.
// The address and control fields (0xff 0x03) are optional, and the
// protocol can have one byte (RFC 1661 sections 6.5 and 6.6).
//
//   - f: the frame from Reader.ReadFrame.
func splitFrame(f []byte) (uint16, []byte, error) {
	if len(f) >= 2 && f[0] == 0xff && f[1] == 0x03 {
		f = f[2:]
	}
	if len(f) == 0 {
		return 0, nil, errShort
	}
	if f[0]&1 == 1 { // a compressed protocol field: the low byte is odd
		return uint16(f[0]), f[1:], nil
	}
	if len(f) < 2 {
		return 0, nil, errShort
	}
	return binary.BigEndian.Uint16(f), f[2:], nil
}

// appendFrame appends the address, control and protocol fields to b.
// D-PBX does not compress the fields.
func appendFrame(b []byte, proto uint16) []byte {
	return binary.BigEndian.AppendUint16(append(b, 0xff, 0x03), proto)
}

// control is one packet of a control protocol: LCP, IPCP, PAP or CHAP.
type control struct {
	code byte
	id   byte
	data []byte
}

// parseControl reads the header of a control packet. Bytes after the
// length field are padding, and parseControl drops them.
func parseControl(b []byte) (control, error) {
	if len(b) < 4 {
		return control{}, errShort
	}
	n := int(binary.BigEndian.Uint16(b[2:]))
	if n < 4 || n > len(b) {
		return control{}, errShort
	}
	return control{code: b[0], id: b[1], data: b[4:n]}, nil
}

// append writes the packet after b.
func (c control) append(b []byte) []byte {
	b = append(b, c.code, c.id)
	b = binary.BigEndian.AppendUint16(b, uint16(4+len(c.data)))
	return append(b, c.data...)
}

// option is one configuration option: a type and its data.
type option struct {
	typ  byte
	data []byte
}

// parseOptions reads the options of a Configure packet.
func parseOptions(b []byte) ([]option, error) {
	var opts []option
	for len(b) > 0 {
		if len(b) < 2 || b[1] < 2 || int(b[1]) > len(b) {
			return nil, errShort
		}
		opts = append(opts, option{typ: b[0], data: b[2:b[1]]})
		b = b[b[1]:]
	}
	return opts, nil
}

// appendOptions writes options after b.
func appendOptions(b []byte, opts []option) []byte {
	for _, o := range opts {
		b = append(b, o.typ, byte(2+len(o.data)))
		b = append(b, o.data...)
	}
	return b
}

// u16 and u32 return the option data as numbers, and false if the data
// has a different length.
func (o option) u16() (uint16, bool) {
	if len(o.data) != 2 {
		return 0, false
	}
	return binary.BigEndian.Uint16(o.data), true
}

func (o option) u32() (uint32, bool) {
	if len(o.data) != 4 {
		return 0, false
	}
	return binary.BigEndian.Uint32(o.data), true
}

// u32Option returns an option with a 4-byte value.
func u32Option(typ byte, v uint32) option {
	return option{typ: typ, data: binary.BigEndian.AppendUint32(nil, v)}
}

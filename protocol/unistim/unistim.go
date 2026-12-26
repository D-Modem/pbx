// Package unistim is the UNISTIM protocol of the Nortel and Avaya IP
// phones of the 1100 and 1200 series and of the i2002, i2004 and i2050
// phones. The phones and the server send UDP packets on port 5000.
//
// Each packet has a header of 6 bytes: two bytes 0000 (FFFF for the
// discovery packet of a phone), a sequence number, the packet type and
// the direction. Each side acknowledges each request of the other side,
// and sends again the requests that are not acknowledged (Session).
//
// The data of a request from the server is a list of commands. Each
// command starts with its manager (audio, display, keys or basic), and
// its length. The data of a request from the phone is an event: a key,
// the hook, or an answer to a query (Event).
package unistim

import (
	"encoding/binary"
	"fmt"
)

// Port is the UDP port of UNISTIM.
const Port = 5000

// HeaderSize is the size of the header of a packet.
const HeaderSize = 6

// Type is the type of a packet.
type Type byte

// The types of packets.
const (
	// Resend asks the other side to send its requests again.
	Resend Type = 0
	// Ack acknowledges the request with the sequence number.
	Ack Type = 1
	// Request has data: commands or an event.
	Request Type = 2
)

// The directions of packets.
const (
	ToPhone   byte = 1
	FromPhone byte = 2
)

// Header is the header of a packet that is not a discovery packet.
type Header struct {
	Seq  uint16
	Type Type
	Dir  byte
}

// Append adds the header to b.
//
//   - b: the buffer.
func (h Header) Append(b []byte) []byte {
	b = append(b, 0, 0)
	b = binary.BigEndian.AppendUint16(b, h.Seq)
	return append(b, byte(h.Type), h.Dir)
}

// ParseHeader reads the header of a packet. It returns an error for a
// short packet or a packet that does not start with 0000.
//
//   - p: the packet.
func ParseHeader(p []byte) (Header, error) {
	if len(p) < HeaderSize {
		return Header{}, fmt.Errorf("unistim: short packet of %d bytes", len(p))
	}
	if p[0] != 0 || p[1] != 0 {
		return Header{}, fmt.Errorf("unistim: bad packet start %02x%02x", p[0], p[1])
	}
	return Header{Seq: binary.BigEndian.Uint16(p[2:]), Type: Type(p[4]), Dir: p[5]}, nil
}

// discovery is the packet that a phone sends first to find its server.
var discovery = []byte{0xff, 0xff, 0xff, 0xff, 0x02, 0x02, 0xff, 0xff, 0xff, 0xff, 0x9e, 0x03, 0x08}

// IsDiscovery tells if a packet is the discovery packet of a phone.
//
//   - p: the packet.
func IsDiscovery(p []byte) bool { return string(p) == string(discovery) }

// DiscoveryAck is the answer to a discovery packet. It also sets the
// sequence numbers of the two sides to 0.
var DiscoveryAck = []byte{0, 0, 0, 0, 0, 1}

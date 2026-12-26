// Package itelex is the i-Telex protocol: telex connections between
// teleprinters over TCP, and the query of the telex number server
// (TNS) for the address of a telex number.
//
// A connection carries packets: one type octet, one length octet and
// the data. The text is 5-bit ITA2 codes, one code in each octet, with
// the bits in the reverse order (bit 4 of the octet is the first data
// bit).
package itelex

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"
)

// The packet types.
const (
	Heartbeat   = 0x00
	DirectDial  = 0x01
	BaudotData  = 0x02
	End         = 0x03
	Reject      = 0x04
	Acknowledge = 0x06
	Version     = 0x07
	SelfTest    = 0x08
	RemoteConf  = 0x09
)

// ProtocolVersion is the version of the protocol that D-PBX speaks.
const ProtocolVersion = 1

// MaxData is the most codes in one BaudotData packet.
const MaxData = 50

// The reasons of a Reject packet.
const (
	RejectDisabled = "abs" // the line is not in service
	RejectOccupied = "occ" // the line has a connection
	RejectDerailed = "der" // the teleprinter did not start
	RejectNotAllow = "na"  // the extension is not allowed
	RejectNoConn   = "nc"  // no connection
)

// Packet is one i-Telex packet.
type Packet struct {
	Type byte
	Data []byte
}

// String gives the name of the packet type and its data, for the
// logs.
func (p Packet) String() string {
	names := map[byte]string{Heartbeat: "heartbeat", DirectDial: "direct dial", BaudotData: "baudot",
		End: "end", Reject: "reject", Acknowledge: "ack", Version: "version"}
	if n, ok := names[p.Type]; ok {
		return fmt.Sprintf("%s %x", n, p.Data)
	}
	return fmt.Sprintf("type 0x%02x %x", p.Type, p.Data)
}

// ErrASCII is returned by Read when the first octet is not a packet
// type: the peer sends plain ASCII text (a telnet connection).
var ErrASCII = errors.New("itelex: ASCII connection")

// Read reads one packet.
//
//   - r: the connection.
func Read(r *bufio.Reader) (Packet, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Packet{}, err
	}
	if hdr[0] > 0x1f && hdr[0] < 0x80 {
		return Packet{}, ErrASCII
	}
	p := Packet{Type: hdr[0], Data: make([]byte, hdr[1])}
	_, err := io.ReadFull(r, p.Data)
	return p, err
}

// Append appends the encoding of a packet.
//
//   - b: the buffer.
//   - p: the packet; its data has at most 255 octets.
func Append(b []byte, p Packet) []byte {
	b = append(b, p.Type, byte(len(p.Data)))
	return append(b, p.Data...)
}

// Flip reverses the order of the 5 bits of each code, to and from the
// order of the protocol. It changes b.
//
//   - b: the codes.
func Flip(b []byte) []byte {
	for i, c := range b {
		var r byte
		for bit := range 5 {
			if c>>bit&1 == 1 {
				r |= 1 << (4 - bit)
			}
		}
		b[i] = r
	}
	return b
}

// EncodeExtension gives the octet of a DirectDial packet for an
// extension: "" is 0, "00"-"99" are 100 and 1-99, "0"-"9" are 110 and
// 101-109.
//
//   - ext: the extension, up to 2 digits.
func EncodeExtension(ext string) (byte, error) {
	if ext == "" {
		return 0, nil
	}
	n := 0
	for _, r := range ext {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("itelex: bad extension %q", ext)
		}
		n = n*10 + int(r-'0')
	}
	switch len(ext) {
	case 1:
		if n == 0 {
			return 110, nil
		}
		return byte(100 + n), nil
	case 2:
		if n == 0 {
			return 100, nil
		}
		return byte(n), nil
	}
	return 0, fmt.Errorf("itelex: bad extension %q", ext)
}

// DecodeExtension gives the extension of the octet of a DirectDial
// packet: "" for 0 or a bad value.
//
//   - b: the octet.
func DecodeExtension(b byte) string {
	switch {
	case b >= 1 && b <= 100:
		return fmt.Sprintf("%02d", b%100)
	case b >= 101 && b <= 110:
		return fmt.Sprintf("%d", b%10)
	}
	return ""
}

// VersionPacket makes the Version packet of D-PBX.
//
//   - name: the software version text, at most 18 characters.
func VersionPacket(name string) Packet {
	if len(name) > 18 {
		name = name[:18]
	}
	return Packet{Type: Version, Data: append([]byte{ProtocolVersion}, name+"\x00"...)}
}

// Peer is the entry of a telex number in the number server.
type Peer struct {
	Number    uint32
	Name      string
	Type      byte // 1, 2, 5: i-Telex (Baudot); 3, 4: ASCII
	Host      string
	Addr      netip.Addr
	Port      uint16
	Extension string
}

// Target gives the address to connect to: the host name for types 1
// and 3, else the IP address.
func (p Peer) Target() string {
	host := p.Addr.String()
	if (p.Type == 1 || p.Type == 3) && p.Host != "" {
		host = p.Host
	}
	return net.JoinHostPort(host, fmt.Sprint(p.Port))
}

// Baudot tells if the peer speaks i-Telex (not ASCII).
func (p Peer) Baudot() bool { return p.Type == 1 || p.Type == 2 || p.Type == 5 }

// TNSPort is the port of the telex number servers.
const TNSPort = 11811

// ErrNotFound is returned by Query when the number has no entry.
var ErrNotFound = errors.New("itelex: number not found")

// The packets of the number server.
const (
	peerQuery    = 0x03
	peerNotFound = 0x04
	peerReplyV1  = 0x05
	peerReplyLen = 100
)

// Query asks a telex number server for the entry of a number.
//
//   - server: the address of the server, "host:port".
//   - number: the telex number.
//   - timeout: the time for the connection and the answer.
func Query(server string, number uint32, timeout time.Duration) (Peer, error) {
	conn, err := net.DialTimeout("tcp", server, timeout)
	if err != nil {
		return Peer{}, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(timeout))
	q := []byte{peerQuery, 5, 0, 0, 0, 0, 1}
	binary.LittleEndian.PutUint32(q[2:], number)
	if _, err := conn.Write(q); err != nil {
		return Peer{}, err
	}
	r := bufio.NewReader(conn)
	p, err := Read(r)
	if err != nil {
		return Peer{}, err
	}
	return ParseReply(p)
}

// ParseReply reads the answer of a number server.
//
//   - p: the packet of the answer.
func ParseReply(p Packet) (Peer, error) {
	switch {
	case p.Type == peerNotFound:
		return Peer{}, ErrNotFound
	case p.Type != peerReplyV1 || len(p.Data) != peerReplyLen:
		return Peer{}, fmt.Errorf("itelex: bad answer of the number server: %v", p)
	}
	d := p.Data
	peer := Peer{
		Number:    binary.LittleEndian.Uint32(d[0:4]),
		Name:      cstring(d[4:44]),
		Type:      d[46],
		Host:      cstring(d[47:87]),
		Addr:      netip.AddrFrom4([4]byte(d[87:91])),
		Port:      binary.LittleEndian.Uint16(d[91:93]),
		Extension: DecodeExtension(d[93]),
	}
	if peer.Type == 0 || peer.Type > 5 {
		return peer, fmt.Errorf("itelex: number %d has the type %d", peer.Number, peer.Type)
	}
	return peer, nil
}

// cstring gives the ISO 8859-1 text before the first 0 octet.
//
//   - b: the field.
func cstring(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		if c == 0 {
			break
		}
		sb.WriteRune(rune(c))
	}
	return sb.String()
}

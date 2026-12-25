package pcap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"time"
)

// Packet is one UDP datagram of a capture file.
type Packet struct {
	Time     time.Time
	Src, Dst netip.AddrPort
	Payload  []byte
}

// Reader reads the UDP datagrams of a capture file with the link type
// "raw IP", as Writer writes it. It skips the packets that are not UDP.
type Reader struct {
	r   io.Reader
	buf []byte
}

// ErrFormat tells that a file is not a capture file that Reader reads.
var ErrFormat = errors.New("pcap: not a raw IP capture file with microsecond time stamps")

// NewReader reads the file header and returns a Reader.
func NewReader(r io.Reader) (*Reader, error) {
	var h [24]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(h[0:]) != 0xa1b2c3d4 || binary.LittleEndian.Uint32(h[20:]) != LinkTypeRaw {
		return nil, ErrFormat
	}
	return &Reader{r: r, buf: make([]byte, snapLen)}, nil
}

// Next returns the next UDP datagram, or io.EOF at the end. The payload
// is valid until the next call.
func (r *Reader) Next() (Packet, error) {
	for {
		var h [16]byte
		if _, err := io.ReadFull(r.r, h[:]); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				err = io.EOF // a capture that is still being written
			}
			return Packet{}, err
		}
		n := binary.LittleEndian.Uint32(h[8:])
		if n > snapLen {
			return Packet{}, fmt.Errorf("pcap: packet of %d bytes", n)
		}
		b := r.buf[:n]
		if _, err := io.ReadFull(r.r, b); err != nil {
			return Packet{}, io.EOF
		}
		t := time.Unix(int64(binary.LittleEndian.Uint32(h[0:])), int64(binary.LittleEndian.Uint32(h[4:]))*1000)
		if p, ok := parseUDP(b); ok {
			p.Time = t
			return p, nil
		}
	}
}

// parseUDP reads the IP header and the UDP header of a packet.
func parseUDP(b []byte) (Packet, bool) {
	if len(b) < 1 {
		return Packet{}, false
	}
	var src, dst netip.Addr
	var rest []byte
	switch b[0] >> 4 {
	case 4:
		ihl := int(b[0]&0x0f) * 4
		if len(b) < ihl || ihl < 20 || b[9] != 17 {
			return Packet{}, false
		}
		src, dst = netip.AddrFrom4([4]byte(b[12:16])), netip.AddrFrom4([4]byte(b[16:20]))
		rest = b[ihl:]
	case 6:
		if len(b) < 40 || b[6] != 17 {
			return Packet{}, false
		}
		src, dst = netip.AddrFrom16([16]byte(b[8:24])), netip.AddrFrom16([16]byte(b[24:40]))
		rest = b[40:]
	default:
		return Packet{}, false
	}
	if len(rest) < 8 {
		return Packet{}, false
	}
	return Packet{
		Src:     netip.AddrPortFrom(src, binary.BigEndian.Uint16(rest[0:])),
		Dst:     netip.AddrPortFrom(dst, binary.BigEndian.Uint16(rest[2:])),
		Payload: rest[8:],
	}, true
}

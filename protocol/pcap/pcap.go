// Package pcap writes packet capture files (the classic libpcap format)
// that Wireshark and tcpdump read. D-PBX writes one file for each call
// when capture is on for that call.
//
// The core sees only UDP payloads (SIP and RTP), not whole packets.
// Thus, the writer makes an IPv4 or IPv6 header and a UDP header for
// each payload, from the addresses that the core knows.
package pcap

import (
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"sync"
	"time"
)

// LinkTypeRaw is the link type of a raw IPv4 or IPv6 packet.
const LinkTypeRaw = 101

// snapLen is the largest packet in the file.
const snapLen = 65535

// Writer writes a capture file. It is safe for use by more than one
// goroutine.
type Writer struct {
	mu  sync.Mutex
	w   io.Writer
	buf []byte
}

// ErrFamily tells that the source and the destination are not the same
// address family.
var ErrFamily = errors.New("pcap: source and destination are not the same IP version")

// NewWriter writes the file header and returns a Writer.
//
//   - w: the file.
func NewWriter(w io.Writer) (*Writer, error) {
	var h [24]byte
	binary.LittleEndian.PutUint32(h[0:], 0xa1b2c3d4) // microsecond time stamps
	binary.LittleEndian.PutUint16(h[4:], 2)
	binary.LittleEndian.PutUint16(h[6:], 4)
	binary.LittleEndian.PutUint32(h[16:], snapLen)
	binary.LittleEndian.PutUint32(h[20:], LinkTypeRaw)
	if _, err := w.Write(h[:]); err != nil {
		return nil, err
	}
	return &Writer{w: w, buf: make([]byte, 0, 2048)}, nil
}

// WriteLocal writes one UDP datagram that a local socket sent or
// received. A local address of the other IP version than the remote
// address, for example the "[::]" of a socket on all addresses, becomes
// the unspecified address of the version of the remote address.
//
//   - t: the time of the packet.
//   - out: the local socket sent the packet.
//   - local, remote: the addresses of the socket and of the peer.
//   - payload: the UDP payload.
func (w *Writer) WriteLocal(t time.Time, out bool, local, remote netip.AddrPort, payload []byte) error {
	if !local.Addr().IsValid() || local.Addr().Unmap().Is4() != remote.Addr().Unmap().Is4() {
		any := netip.IPv4Unspecified()
		if !remote.Addr().Unmap().Is4() {
			any = netip.IPv6Unspecified()
		}
		local = netip.AddrPortFrom(any, local.Port())
	}
	if out {
		return w.WriteUDP(t, local, remote, payload)
	}
	return w.WriteUDP(t, remote, local, payload)
}

// WriteUDP writes one UDP datagram.
//
//   - t: the time of the packet.
//   - src, dst: the addresses and ports.
//   - payload: the UDP payload, for example an RTP packet.
func (w *Writer) WriteUDP(t time.Time, src, dst netip.AddrPort, payload []byte) error {
	sa, da := src.Addr().Unmap(), dst.Addr().Unmap()
	if sa.Is4() != da.Is4() {
		return ErrFamily
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	b := w.buf[:16] // the record header; filled in below
	udpLen := 8 + len(payload)
	ipStart := len(b)
	if sa.Is4() {
		b = appendIPv4(b, sa, da, udpLen)
	} else {
		b = appendIPv6(b, sa, da, udpLen)
	}
	udpStart := len(b)
	b = binary.BigEndian.AppendUint16(b, src.Port())
	b = binary.BigEndian.AppendUint16(b, dst.Port())
	b = binary.BigEndian.AppendUint16(b, uint16(udpLen))
	b = append(b, 0, 0) // the checksum; 0 is "none" for IPv4
	b = append(b, payload...)
	if !sa.Is4() {
		// IPv6 requires a UDP checksum.
		binary.BigEndian.PutUint16(b[udpStart+6:], udpChecksum6(sa, da, b[udpStart:]))
	}

	n := len(b) - ipStart
	us := t.UnixMicro()
	binary.LittleEndian.PutUint32(b[0:], uint32(us/1e6))
	binary.LittleEndian.PutUint32(b[4:], uint32(us%1e6))
	binary.LittleEndian.PutUint32(b[8:], uint32(min(n, snapLen)))
	binary.LittleEndian.PutUint32(b[12:], uint32(n))
	w.buf = b[:0]
	_, err := w.w.Write(b[:16+min(n, snapLen)])
	return err
}

// appendIPv4 appends an IPv4 header of 20 bytes.
//
//   - src, dst: the addresses.
//   - udpLen: the length of the UDP header and payload.
func appendIPv4(b []byte, src, dst netip.Addr, udpLen int) []byte {
	start := len(b)
	b = append(b, 0x45, 0)
	b = binary.BigEndian.AppendUint16(b, uint16(20+udpLen))
	b = append(b, 0, 0, 0x40, 0, 64, 17, 0, 0) // id, don't fragment, TTL 64, UDP, checksum
	s4, d4 := src.As4(), dst.As4()
	b = append(b, s4[:]...)
	b = append(b, d4[:]...)
	binary.BigEndian.PutUint16(b[start+10:], checksum(0, b[start:start+20]))
	return b
}

// appendIPv6 appends an IPv6 header of 40 bytes.
//
//   - src, dst: the addresses.
//   - udpLen: the length of the UDP header and payload.
func appendIPv6(b []byte, src, dst netip.Addr, udpLen int) []byte {
	b = append(b, 0x60, 0, 0, 0)
	b = binary.BigEndian.AppendUint16(b, uint16(udpLen))
	b = append(b, 17, 64) // UDP, hop limit 64
	s, d := src.As16(), dst.As16()
	b = append(b, s[:]...)
	return append(b, d[:]...)
}

// udpChecksum6 returns the UDP checksum over the IPv6 pseudo-header.
//
//   - src, dst: the addresses.
//   - udp: the UDP header (checksum 0) and payload.
func udpChecksum6(src, dst netip.Addr, udp []byte) uint16 {
	s, d := src.As16(), dst.As16()
	var sum uint32
	sum = sumWords(sum, s[:])
	sum = sumWords(sum, d[:])
	sum += uint32(len(udp)) + 17
	c := checksum(sum, udp)
	if c == 0 {
		return 0xffff
	}
	return c
}

// checksum returns the Internet checksum (RFC 1071) of b, starting from
// a partial sum.
func checksum(sum uint32, b []byte) uint16 {
	sum = sumWords(sum, b)
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// sumWords adds the 16-bit big-endian words of b to sum. An odd last
// byte is padded with zero.
func sumWords(sum uint32, b []byte) uint32 {
	for len(b) >= 2 {
		sum += uint32(b[0])<<8 | uint32(b[1])
		b = b[2:]
	}
	if len(b) == 1 {
		sum += uint32(b[0]) << 8
	}
	return sum
}

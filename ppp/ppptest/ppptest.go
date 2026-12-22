// Package ppptest has test helpers for PPP links: an ICMP echo
// request and a check of its reply.
package ppptest

import "encoding/binary"

// ICMPEcho returns an IPv4 packet with an ICMP echo request.
//
//   - src, dst: the addresses.
//   - seq: the sequence number of the request.
func ICMPEcho(src, dst [4]byte, seq uint16) []byte {
	p := make([]byte, 28+8)
	p[0], p[8], p[9] = 0x45, 64, 1 // version and header length, TTL, ICMP
	binary.BigEndian.PutUint16(p[2:], uint16(len(p)))
	copy(p[12:], src[:])
	copy(p[16:], dst[:])
	binary.BigEndian.PutUint16(p[10:], Checksum(p[:20]))
	icmp := p[20:]
	icmp[0] = 8 // echo request
	binary.BigEndian.PutUint16(icmp[4:], 0xd0d0)
	binary.BigEndian.PutUint16(icmp[6:], seq)
	copy(icmp[8:], "D-PBX ok")
	binary.BigEndian.PutUint16(icmp[2:], Checksum(icmp))
	return p
}

// IsEchoReply tells if p is an ICMP echo reply with the sequence
// number seq.
func IsEchoReply(p []byte, seq uint16) bool {
	return len(p) >= 28 && p[0]>>4 == 4 && p[9] == 1 && p[20] == 0 && binary.BigEndian.Uint16(p[26:]) == seq
}

// Checksum returns the Internet checksum of b (RFC 1071).
func Checksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum > 0xffff {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

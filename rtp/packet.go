// Package rtp reads RTP packets (RFC 3550) and keeps the receive
// statistics of a stream: loss, jitter, reorder, duplicates and the
// clock drift of the sender. The web GUI shows these statistics for
// each call, because they tell if a line can carry a modem call.
package rtp

import (
	"encoding/binary"
	"errors"
)

// HeaderSize is the size of an RTP header with no CSRC and no
// extension.
const HeaderSize = 12

// Packet is a parsed RTP packet. Payload refers to the input buffer.
type Packet struct {
	Marker      bool
	PayloadType uint8
	Seq         uint16
	Timestamp   uint32
	SSRC        uint32
	Payload     []byte
}

// ErrPacket tells that a buffer is not a valid RTP version 2 packet.
var ErrPacket = errors.New("rtp: not a valid RTP packet")

// Parse reads an RTP packet. It skips the CSRC list, the header
// extension and the padding. It does not copy the payload.
//
//   - b: one UDP payload.
func (p *Packet) Parse(b []byte) error {
	if len(b) < HeaderSize || b[0]>>6 != 2 {
		return ErrPacket
	}
	n := HeaderSize + 4*int(b[0]&0x0f) // the CSRC list
	if b[0]&0x10 != 0 {                // a header extension
		if len(b) < n+4 {
			return ErrPacket
		}
		n += 4 + 4*int(binary.BigEndian.Uint16(b[n+2:]))
	}
	end := len(b)
	if b[0]&0x20 != 0 { // padding: the last byte is its length
		end -= int(b[len(b)-1])
	}
	if n > end {
		return ErrPacket
	}
	p.Marker = b[1]&0x80 != 0
	p.PayloadType = b[1] & 0x7f
	p.Seq = binary.BigEndian.Uint16(b[2:])
	p.Timestamp = binary.BigEndian.Uint32(b[4:])
	p.SSRC = binary.BigEndian.Uint32(b[8:])
	p.Payload = b[n:end]
	return nil
}

// Append appends the packet, with a 12-byte header, to b.
//
//   - b: the buffer to append to; it can be nil.
func (p *Packet) Append(b []byte) []byte {
	m := p.PayloadType & 0x7f
	if p.Marker {
		m |= 0x80
	}
	b = append(b, 0x80, m)
	b = binary.BigEndian.AppendUint16(b, p.Seq)
	b = binary.BigEndian.AppendUint32(b, p.Timestamp)
	b = binary.BigEndian.AppendUint32(b, p.SSRC)
	return append(b, p.Payload...)
}

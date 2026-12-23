// Package iax encodes and decodes the messages of IAX2, the
// Inter-Asterisk eXchange protocol version 2 (RFC 5456): full frames,
// mini frames and information elements. It also has the MD5
// authentication and the call tokens of IAX2. It has no sockets: the
// channel.iax module sends and receives the frames.
package iax

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// The frame types of a full frame (RFC 5456 section 8.2).
const (
	TypeDTMFEnd  = 0x01 // a DTMF digit ends; the subclass is the digit
	TypeVoice    = 0x02 // audio; the subclass is the format
	TypeVideo    = 0x03
	TypeControl  = 0x04 // call control; the subclass is a Ctl value
	TypeNull     = 0x05
	TypeIAX      = 0x06 // protocol control; the subclass is a Cmd value
	TypeText     = 0x07
	TypeImage    = 0x08
	TypeHTML     = 0x09
	TypeCNG      = 0x0a // comfort noise
	TypeDTMFBgn  = 0x0c // a DTMF digit starts
	headerFull   = 12   // the length of the header of a full frame
	headerMini   = 4    // the length of the header of a mini frame
	maxCallNo    = 0x7fff
	fullBit      = 0x8000 // the F bit: a full frame
	retransmitBt = 0x8000 // the R bit: a retransmitted full frame
)

// The subclasses of IAX frames (RFC 5456 section 8.4).
const (
	CmdNew       = 0x01
	CmdPing      = 0x02
	CmdPong      = 0x03
	CmdAck       = 0x04
	CmdHangup    = 0x05
	CmdReject    = 0x06
	CmdAccept    = 0x07
	CmdAuthReq   = 0x08
	CmdAuthRep   = 0x09
	CmdInval     = 0x0a
	CmdLagRq     = 0x0b
	CmdLagRp     = 0x0c
	CmdRegReq    = 0x0d
	CmdRegAuth   = 0x0e
	CmdRegAck    = 0x0f
	CmdRegRej    = 0x10
	CmdRegRel    = 0x11
	CmdVNAK      = 0x12
	CmdPoke      = 0x1e
	CmdUnsupport = 0x21
	CmdCallToken = 0x28 // a call token for a new call (an Asterisk extension)
)

// The subclasses of control frames (RFC 5456 section 8.3).
const (
	CtlHangup     = 0x01
	CtlRinging    = 0x03
	CtlAnswer     = 0x04
	CtlBusy       = 0x05
	CtlCongestion = 0x08
	CtlProgress   = 0x0e
	CtlProceeding = 0x0f
	CtlHold       = 0x10
	CtlUnhold     = 0x11
	CtlSrcUpdate  = 0x14 // new media source; Asterisk sends it
)

// ErrShort tells that a packet is too short for an IAX2 frame.
var ErrShort = errors.New("iax: packet too short")

// Full is a full frame: a frame with sequence numbers that the far end
// acknowledges (except ACK and some others).
type Full struct {
	Src     uint16 // the call number of the sender
	Dst     uint16 // the call number of the receiver; 0 for a new call
	Retrans bool   // the frame is a retransmission
	TS      uint32 // milliseconds since the start of the call
	OSeq    uint8  // the outbound sequence number
	ISeq    uint8  // the next inbound sequence number that the sender expects
	Type    uint8
	Sub     uint64 // the subclass; a voice format can be a bit above bit 6
	Data    []byte // the payload: information elements or media; a part of the packet
}

// Mini is a mini frame: audio with no sequence numbers.
type Mini struct {
	Src  uint16 // the call number of the sender
	TS   uint16 // the low 16 bits of the timestamp
	Data []byte // the audio; a part of the packet
}

// IsFull tells if a packet is a full frame.
func IsFull(pkt []byte) bool { return len(pkt) >= 2 && pkt[0]&0x80 != 0 }

// ParseFull decodes a full frame. Data refers to pkt.
func ParseFull(pkt []byte) (Full, error) {
	if len(pkt) < headerFull || pkt[0]&0x80 == 0 {
		return Full{}, ErrShort
	}
	src := binary.BigEndian.Uint16(pkt[0:])
	dst := binary.BigEndian.Uint16(pkt[2:])
	f := Full{
		Src: src & maxCallNo, Dst: dst & maxCallNo, Retrans: dst&retransmitBt != 0,
		TS: binary.BigEndian.Uint32(pkt[4:]), OSeq: pkt[8], ISeq: pkt[9], Type: pkt[10],
		Data: pkt[headerFull:],
	}
	f.Sub = decodeSub(pkt[11])
	return f, nil
}

// ParseMini decodes a mini frame. Data refers to pkt.
func ParseMini(pkt []byte) (Mini, error) {
	if len(pkt) < headerMini || pkt[0]&0x80 != 0 {
		return Mini{}, ErrShort
	}
	return Mini{Src: binary.BigEndian.Uint16(pkt) & maxCallNo, TS: binary.BigEndian.Uint16(pkt[2:]), Data: pkt[headerMini:]}, nil
}

// Append encodes the frame at the end of b.
func (f Full) Append(b []byte) []byte {
	dst := f.Dst & maxCallNo
	if f.Retrans {
		dst |= retransmitBt
	}
	b = binary.BigEndian.AppendUint16(b, f.Src&maxCallNo|fullBit)
	b = binary.BigEndian.AppendUint16(b, dst)
	b = binary.BigEndian.AppendUint32(b, f.TS)
	b = append(b, f.OSeq, f.ISeq, f.Type, encodeSub(f.Sub))
	return append(b, f.Data...)
}

// Append encodes the frame at the end of b.
func (m Mini) Append(b []byte) []byte {
	b = binary.BigEndian.AppendUint16(b, m.Src&maxCallNo)
	b = binary.BigEndian.AppendUint16(b, m.TS)
	return append(b, m.Data...)
}

// encodeSub encodes a subclass. A value above 0x7f must be a power of
// two: the byte is then the C bit and the bit number (section 8.1.1.6).
func encodeSub(v uint64) byte {
	if v < 0x80 {
		return byte(v)
	}
	n := 0
	for v > 1 {
		v >>= 1
		n++
	}
	return 0x80 | byte(n)
}

// decodeSub decodes a subclass byte.
func decodeSub(b byte) uint64 {
	if b&0x80 == 0 {
		return uint64(b)
	}
	return 1 << (b & 0x7f)
}

// NeedsAck tells if the receiver of the frame must answer it with an
// ACK, or with another response that acknowledges it.
func (f Full) NeedsAck() bool {
	if f.Type != TypeIAX {
		return true
	}
	switch f.Sub {
	case CmdAck, CmdInval, CmdVNAK, CmdCallToken:
		return false
	}
	return true
}

// Counts tells if the frame uses a sequence number: the sender
// increments OSeq after it (section 8.1.2).
func (f Full) Counts() bool {
	if f.Type != TypeIAX {
		return true
	}
	switch f.Sub {
	case CmdAck, CmdInval, CmdVNAK:
		return false
	}
	return true
}

// String describes the frame, for the logs.
func (f Full) String() string {
	if f.Type == TypeIAX {
		return fmt.Sprintf("IAX %s %d->%d o%d i%d", cmdName(f.Sub), f.Src, f.Dst, f.OSeq, f.ISeq)
	}
	return fmt.Sprintf("type %d/%d %d->%d o%d i%d", f.Type, f.Sub, f.Src, f.Dst, f.OSeq, f.ISeq)
}

// cmdName returns the name of an IAX subclass.
func cmdName(c uint64) string {
	names := map[uint64]string{CmdNew: "NEW", CmdPing: "PING", CmdPong: "PONG", CmdAck: "ACK", CmdHangup: "HANGUP",
		CmdReject: "REJECT", CmdAccept: "ACCEPT", CmdAuthReq: "AUTHREQ", CmdAuthRep: "AUTHREP", CmdInval: "INVAL",
		CmdLagRq: "LAGRQ", CmdLagRp: "LAGRP", CmdRegReq: "REGREQ", CmdRegAuth: "REGAUTH", CmdRegAck: "REGACK",
		CmdRegRej: "REGREJ", CmdRegRel: "REGREL", CmdVNAK: "VNAK", CmdPoke: "POKE", CmdCallToken: "CALLTOKEN"}
	if n, ok := names[c]; ok {
		return n
	}
	return fmt.Sprintf("0x%02x", c)
}

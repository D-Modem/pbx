// Package q921 is the data link layer of the ISDN D channel (ITU-T
// Q.921, LAPD): frames, the set-up of a data link, numbered
// information frames with acknowledgement, and the assignment of TEI
// values on a basic rate line.
package q921

import (
	"errors"
	"fmt"
)

// The SAPI values.
const (
	SAPICall uint8 = 0  // call control (Q.931)
	SAPIMgmt uint8 = 63 // layer management (TEI assignment)
)

// TEIGroup is the broadcast TEI.
const TEIGroup uint8 = 127

// Kind is the kind of a frame.
type Kind uint8

// The frame kinds.
const (
	I     Kind = iota + 1 // information, numbered
	RR                    // receive ready
	RNR                   // receive not ready
	REJ                   // reject
	SABME                 // set asynchronous balanced mode extended
	DM                    // disconnected mode
	UI                    // unnumbered information
	DISC                  // disconnect
	UA                    // unnumbered acknowledgement
	FRMR                  // frame reject
	XID                   // exchange identification
)

// kindNames are the names of the kinds.
var kindNames = [...]string{"?", "I", "RR", "RNR", "REJ", "SABME", "DM", "UI", "DISC", "UA", "FRMR", "XID"}

// String returns the name of the kind.
func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "?"
}

// unnumbered are the control octets of the U frames, without the P/F
// bit (0x10).
var unnumbered = map[Kind]byte{SABME: 0x6f, DM: 0x0f, UI: 0x03, DISC: 0x43, UA: 0x63, FRMR: 0x87, XID: 0xaf}

// Frame is one LAPD frame, without the flags and the FCS.
type Frame struct {
	SAPI    uint8
	TEI     uint8
	Command bool // the C/R bit means a command (it depends on the side)
	Kind    Kind
	PF      bool  // the poll or final bit
	NS, NR  uint8 // the sequence numbers of I and S frames
	Info    []byte
}

// The errors of Decode.
var (
	ErrShort  = errors.New("q921: frame too short")
	ErrFormat = errors.New("q921: bad frame")
)

// Append adds the encoded frame to b.
//
//   - network: true on the network side. The C/R bit of a command is 1
//     from the network and 0 from the user.
func (f Frame) Append(b []byte, network bool) []byte {
	cr := f.Command == network
	var c byte
	if cr {
		c = 2
	}
	b = append(b, f.SAPI<<2|c, f.TEI<<1|1)
	var pf byte
	if f.PF {
		pf = 1
	}
	switch f.Kind {
	case I:
		b = append(b, f.NS<<1, f.NR<<1|pf)
	case RR, RNR, REJ:
		b = append(b, [...]byte{RR: 0x01, RNR: 0x05, REJ: 0x09}[f.Kind], f.NR<<1|pf)
	default:
		b = append(b, unnumbered[f.Kind]|pf<<4)
	}
	return append(b, f.Info...)
}

// Decode reads a frame. f.Info points into b.
//
//   - network: true on the network side, to read the C/R bit.
func Decode(b []byte, network bool) (Frame, error) {
	if len(b) < 3 {
		return Frame{}, ErrShort
	}
	if b[0]&1 != 0 || b[1]&1 != 1 {
		return Frame{}, fmt.Errorf("%w: address", ErrFormat)
	}
	cr := b[0]&2 != 0
	// A command from the far end has the C/R bit of the other side.
	f := Frame{SAPI: b[0] >> 2, TEI: b[1] >> 1, Command: cr != network}
	c := b[2]
	switch {
	case c&1 == 0:
		if len(b) < 4 {
			return f, ErrShort
		}
		f.Kind, f.NS, f.NR, f.PF, f.Info = I, c>>1, b[3]>>1, b[3]&1 != 0, b[4:]
	case c&3 == 1:
		if len(b) < 4 {
			return f, ErrShort
		}
		switch c {
		case 0x01:
			f.Kind = RR
		case 0x05:
			f.Kind = RNR
		case 0x09:
			f.Kind = REJ
		default:
			return f, fmt.Errorf("%w: control 0x%02x", ErrFormat, c)
		}
		f.NR, f.PF = b[3]>>1, b[3]&1 != 0
		if len(b) > 4 {
			return f, fmt.Errorf("%w: information in an S frame", ErrFormat)
		}
	default:
		f.PF = c&0x10 != 0
		for k, v := range unnumbered {
			if c&^0x10 == v {
				f.Kind = k
			}
		}
		if f.Kind == 0 {
			return f, fmt.Errorf("%w: control 0x%02x", ErrFormat, c)
		}
		f.Info = b[3:]
	}
	return f, nil
}

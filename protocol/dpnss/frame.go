// Package dpnss is DPNSS 1 (BTNR 188, NICC ND1301): the signalling of
// UK tie lines between PBXs. The data link (layer 2) runs one data
// link connection (DLC) for each channel on the D channel, with
// compelled signalling. The call control (layer 3) sends short
// messages of IA5 text: the Supplementary Information Strings.
package dpnss

import (
	"errors"
	"fmt"
)

// DLC identifies a data link connection: a real channel (with a
// traffic channel in the timeslot of the same number) or a virtual
// channel (signalling only).
type DLC struct {
	Channel int  // 1 to 15 or 17 to 31 on an E1 line
	Virtual bool // a virtual channel
}

// String returns "real 5" or "virtual 5".
func (d DLC) String() string {
	if d.Virtual {
		return fmt.Sprintf("virtual %d", d.Channel)
	}
	return fmt.Sprintf("real %d", d.Channel)
}

// frameType is the type of a frame (ND1301 section 3, 2.1).
type frameType uint8

// The frame types.
const (
	frameSABMR frameType = iota + 1 // reset a DLC
	frameUA                         // acknowledge a SABMR
	frameUIC                        // UI command: a layer 3 message
	frameUIR                        // UI response: acknowledge a UI(C)
)

// The frame groups of the first address octet (bits 8 to 3).
const (
	groupInfo    = 0x44 // 010001: UI(C) and UI(R)
	groupControl = 0x0c // 000011: SABMR and UA
)

// The control field (ND1301 section 3, figure 3).
const (
	ctlUI    = 0x03 // with the sequence number in bit 5
	ctlSABMR = 0xef
	ctlUA    = 0x63
)

// maxInfo is the longest information field, and thus the longest
// layer 3 message.
const maxInfo = 45

// frame is a decoded frame.
type frame struct {
	typ  frameType
	dlc  DLC
	n    uint8  // N(S) of UI(C) or N(R) of UI(R)
	info []byte // the layer 3 message of UI(C)
}

// errFrame tells that a frame is not valid. The data link ignores it.
var errFrame = errors.New("dpnss: invalid frame")

// command tells whether a frame type is a command.
func (t frameType) command() bool { return t == frameSABMR || t == frameUIC }

// appendFrame encodes a frame with no flags and no FCS. The
// command/response bit is 1 for a command from PBX A and for a response
// from PBX B (ND1301 section 3, figure 2a).
//
//   - a: the sender is PBX A.
func appendFrame(b []byte, f frame, a bool) []byte {
	group, ctl := byte(groupInfo), byte(ctlUI|f.n<<4)
	switch f.typ {
	case frameSABMR:
		group, ctl = groupControl, ctlSABMR
	case frameUA:
		group, ctl = groupControl, ctlUA
	}
	if f.typ.command() == a {
		group |= 0x02
	}
	addr := byte(f.dlc.Channel<<1) | 0x01
	if f.dlc.Virtual {
		addr |= 0x40
	}
	b = append(b, group, addr, ctl)
	return append(b, f.info...)
}

// parseFrame decodes a frame from the far end.
//
//   - a: the local PBX is PBX A, so that the far end is PBX B.
func parseFrame(b []byte, a bool) (frame, error) {
	if len(b) < 3 || b[0]&0x01 != 0 || b[1]&0x81 != 0x01 {
		return frame{}, errFrame
	}
	f := frame{dlc: DLC{Channel: int(b[1]>>1) & 0x1f, Virtual: b[1]&0x40 != 0}}
	// The far end sends commands with the bit of its letter.
	cmd := (b[0]&0x02 != 0) != a
	switch group, ctl := b[0]&^0x02, b[2]; {
	case group == groupControl && ctl == ctlSABMR && cmd:
		f.typ = frameSABMR
	case group == groupControl && ctl == ctlUA && !cmd:
		f.typ = frameUA
	case group == groupInfo && ctl&^0x10 == ctlUI:
		f.n = ctl >> 4
		f.typ = frameUIR
		if cmd {
			f.typ, f.info = frameUIC, b[3:]
		}
	default:
		return frame{}, errFrame
	}
	// A UI(R) can carry an information field: the data link discards
	// it (ND1301 section 3, 4.4.6.4).
	control := f.typ == frameSABMR || f.typ == frameUA
	if f.dlc.Channel == 0 || (control && len(b) > 3) || len(f.info) > maxInfo {
		return frame{}, errFrame
	}
	return f, nil
}

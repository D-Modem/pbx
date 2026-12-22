package media

import (
	"encoding/binary"
	"errors"
)

// Event is a telephone event of RFC 4733: a DTMF digit or a tone.
// A frame with Frame.Event set carries one event as its payload.
type Event struct {
	Code     byte   // the event code: 0-9, 10 is "*", 11 is "#", 12-15 are A-D
	End      bool   // the last packets of the event have this bit
	Volume   byte   // the power level, 0 to 63 (-dBm0)
	Duration uint16 // the time since the start of the event, in samples
}

// EventSize is the size of an event payload.
const EventSize = 4

// ErrShortEvent tells that an event payload has fewer than 4 bytes.
var ErrShortEvent = errors.New("media: event payload too short")

// ParseEvent reads an RFC 4733 event payload.
//
//   - b: the payload of a telephone-event packet.
func ParseEvent(b []byte) (Event, error) {
	if len(b) < EventSize {
		return Event{}, ErrShortEvent
	}
	return Event{
		Code:     b[0],
		End:      b[1]&0x80 != 0,
		Volume:   b[1] & 0x3f,
		Duration: binary.BigEndian.Uint16(b[2:]),
	}, nil
}

// Append writes the event payload after b and returns the result.
//
//   - b: the buffer to append to.
func (e Event) Append(b []byte) []byte {
	flags := e.Volume & 0x3f
	if e.End {
		flags |= 0x80
	}
	return binary.BigEndian.AppendUint16(append(b, e.Code, flags), e.Duration)
}

// digits are the names of the DTMF event codes 0 to 15.
const digits = "0123456789*#ABCD"

// Digit returns the DTMF digit of the event, or 0 if the code is not a
// DTMF digit.
func (e Event) Digit() byte {
	if int(e.Code) < len(digits) {
		return digits[e.Code]
	}
	return 0
}

// EventCode returns the event code of a DTMF digit, and false if d is
// not a DTMF digit.
//
//   - d: one of 0-9, *, #, A-D (a-d is also accepted).
func EventCode(d byte) (byte, bool) {
	if d >= 'a' && d <= 'd' {
		d -= 'a' - 'A'
	}
	for i := range len(digits) {
		if digits[i] == d {
			return byte(i), true
		}
	}
	return 0, false
}

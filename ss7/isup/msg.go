// Package isup encodes and decodes the messages of the ISDN User Part
// of SS7 (ITU-T Q.763), and runs the call control of the circuits
// (Q.764).
package isup

import (
	"errors"
	"fmt"
)

// Type is the message type code.
type Type uint8

// The message types (Q.763 table 4).
const (
	IAM  Type = 0x01 // initial address
	SAM  Type = 0x02 // subsequent address
	COT  Type = 0x05 // continuity
	ACM  Type = 0x06 // address complete
	CON  Type = 0x07 // connect
	ANM  Type = 0x09 // answer
	REL  Type = 0x0c // release
	SUS  Type = 0x0d // suspend
	RES  Type = 0x0e // resume
	RLC  Type = 0x10 // release complete
	RSC  Type = 0x12 // reset circuit
	BLO  Type = 0x13 // blocking
	UBL  Type = 0x14 // unblocking
	BLA  Type = 0x15 // blocking acknowledgement
	UBA  Type = 0x16 // unblocking acknowledgement
	GRS  Type = 0x17 // circuit group reset
	CGB  Type = 0x18 // circuit group blocking
	CGU  Type = 0x19 // circuit group unblocking
	CGBA Type = 0x1a // circuit group blocking acknowledgement
	CGUA Type = 0x1b // circuit group unblocking acknowledgement
	GRA  Type = 0x29 // circuit group reset acknowledgement
	CPG  Type = 0x2c // call progress
	UCIC Type = 0x2e // unequipped circuit identification code
	CFN  Type = 0x2f // confusion
)

// layout is the format of the body of one message type.
type layout struct {
	name     string
	fixed    int  // the length of the mandatory fixed part
	variable int  // the number of mandatory variable parameters
	optional bool // the message has an optional part
}

// layouts are the formats of the known message types.
var layouts = map[Type]layout{
	IAM: {"IAM", 5, 1, true}, SAM: {"SAM", 0, 1, true}, COT: {"COT", 1, 0, false},
	ACM: {"ACM", 2, 0, true}, CON: {"CON", 2, 0, true}, ANM: {"ANM", 0, 0, true},
	REL: {"REL", 0, 1, true}, SUS: {"SUS", 1, 0, true}, RES: {"RES", 1, 0, true},
	RLC: {"RLC", 0, 0, true}, RSC: {"RSC", 0, 0, false}, BLO: {"BLO", 0, 0, false},
	UBL: {"UBL", 0, 0, false}, BLA: {"BLA", 0, 0, false}, UBA: {"UBA", 0, 0, false},
	GRS: {"GRS", 0, 1, false}, CGB: {"CGB", 1, 1, false}, CGU: {"CGU", 1, 1, false},
	CGBA: {"CGBA", 1, 1, false}, CGUA: {"CGUA", 1, 1, false}, GRA: {"GRA", 0, 1, false},
	CPG: {"CPG", 1, 0, true}, UCIC: {"UCIC", 0, 0, false}, CFN: {"CFN", 0, 1, true},
}

// String returns the name of the type, for example "IAM".
func (t Type) String() string {
	if l, ok := layouts[t]; ok {
		return l.name
	}
	return fmt.Sprintf("0x%02x", uint8(t))
}

// Param is one optional parameter.
type Param struct {
	Name  uint8
	Value []byte
}

// The optional parameter names that D-PBX uses (Q.763 table 5).
const (
	ParamCallingNumber    uint8 = 0x0a
	ParamOptionalBCI      uint8 = 0x29
	ParamRedirectingNum   uint8 = 0x0b
	ParamGenericNumber    uint8 = 0xc0
	ParamBackwardCallInd  uint8 = 0x11
	ParamUserServiceInfo  uint8 = 0x1d
	ParamAccessTransport  uint8 = 0x03
	ParamOriginalCalledNo uint8 = 0x28
)

// Message is one ISUP message.
type Message struct {
	CIC      uint16   // the circuit identification code
	Type     Type     // the message type
	Fixed    []byte   // the mandatory fixed part
	Variable [][]byte // the mandatory variable parameters, in order
	Optional []Param  // the optional parameters
}

// The errors of Decode.
var (
	ErrShort   = errors.New("isup: message too short")
	ErrUnknown = errors.New("isup: unknown message type")
	ErrFormat  = errors.New("isup: bad message format")
)

// Get returns the value of the first optional parameter with the name,
// or nil.
func (m *Message) Get(name uint8) []byte {
	for _, p := range m.Optional {
		if p.Name == name {
			return p.Value
		}
	}
	return nil
}

// Append adds the encoded message to b and returns the result. The
// lengths of the parts must agree with the layout of the type.
func (m Message) Append(b []byte) ([]byte, error) {
	l, ok := layouts[m.Type]
	if !ok {
		return b, fmt.Errorf("%w: %v", ErrUnknown, m.Type)
	}
	if len(m.Fixed) != l.fixed || len(m.Variable) != l.variable || (!l.optional && len(m.Optional) > 0) {
		return b, fmt.Errorf("%w: %v parts", ErrFormat, m.Type)
	}
	b = append(b, byte(m.CIC), byte(m.CIC>>8&0x3f), byte(m.Type))
	b = append(b, m.Fixed...)
	// The pointers: one for each variable parameter, and one for the
	// optional part. Each pointer counts from itself.
	nptr := l.variable
	if l.optional {
		nptr++
	}
	ptrAt := len(b)
	b = append(b, make([]byte, nptr)...)
	for i, v := range m.Variable {
		if len(v) > 255 {
			return b, fmt.Errorf("%w: parameter too long", ErrFormat)
		}
		if err := setPtr(b, ptrAt+i); err != nil {
			return b, err
		}
		b = append(b, byte(len(v)))
		b = append(b, v...)
	}
	if l.optional && len(m.Optional) > 0 {
		if err := setPtr(b, ptrAt+l.variable); err != nil {
			return b, err
		}
		for _, p := range m.Optional {
			if len(p.Value) > 255 || p.Name == 0 {
				return b, fmt.Errorf("%w: bad optional parameter", ErrFormat)
			}
			b = append(b, p.Name, byte(len(p.Value)))
			b = append(b, p.Value...)
		}
		b = append(b, 0) // end of optional parameters
	}
	return b, nil
}

// setPtr sets the pointer at i to the end of b.
func setPtr(b []byte, i int) error {
	d := len(b) - i
	if d > 255 {
		return fmt.Errorf("%w: message too long", ErrFormat)
	}
	b[i] = byte(d)
	return nil
}

// Decode reads a message. The parts of the result point into b.
func Decode(b []byte) (Message, error) {
	if len(b) < 3 {
		return Message{}, ErrShort
	}
	m := Message{CIC: uint16(b[0]) | uint16(b[1]&0x3f)<<8, Type: Type(b[2])}
	l, ok := layouts[m.Type]
	if !ok {
		return m, fmt.Errorf("%w: %v", ErrUnknown, m.Type)
	}
	b = b[3:]
	if len(b) < l.fixed {
		return m, ErrShort
	}
	m.Fixed, b = b[:l.fixed], b[l.fixed:]
	nptr := l.variable
	if l.optional {
		nptr++
	}
	if len(b) < nptr {
		return m, ErrShort
	}
	// param reads the length-prefixed value that the pointer at i
	// points to.
	param := func(i int) ([]byte, error) {
		at := i + int(b[i])
		if b[i] == 0 || at >= len(b) || at+1+int(b[at]) > len(b) {
			return nil, ErrFormat
		}
		return b[at+1 : at+1+int(b[at])], nil
	}
	for i := range l.variable {
		v, err := param(i)
		if err != nil {
			return m, err
		}
		m.Variable = append(m.Variable, v)
	}
	if l.optional && b[l.variable] != 0 {
		at := l.variable + int(b[l.variable])
		for {
			if at >= len(b) {
				return m, ErrFormat
			}
			name := b[at]
			if name == 0 {
				break
			}
			if at+2 > len(b) || at+2+int(b[at+1]) > len(b) {
				return m, ErrFormat
			}
			m.Optional = append(m.Optional, Param{Name: name, Value: b[at+2 : at+2+int(b[at+1])]})
			at += 2 + int(b[at+1])
		}
	}
	return m, nil
}

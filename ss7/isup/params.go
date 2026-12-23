package isup

import (
	"fmt"
	"strings"
)

// Number is a called or calling party number (Q.763 3.9 and 3.10).
type Number struct {
	Digits string // 0-9, and "*" and "#" as the codes 11 and 12
	Nature uint8  // the nature of address: 1 subscriber, 3 national, 4 international
	Plan   uint8  // the numbering plan: 1 ISDN (E.164)
	// Restricted is the presentation restriction of a calling number.
	Restricted bool
	// Complete is the end of the digits (the ST code) of a called
	// number; the calling number has no ST code.
	Complete bool
}

// The natures of address.
const (
	NatureSubscriber    uint8 = 1
	NatureNational      uint8 = 3
	NatureInternational uint8 = 4
)

// digitCode returns the BCD code of a digit, or false.
func digitCode(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c == '*':
		return 11, true
	case c == '#':
		return 12, true
	}
	return 0, false
}

// codeDigit returns the digit of a BCD code; codes with no digit give 0.
func codeDigit(c byte) byte {
	switch {
	case c <= 9:
		return '0' + c
	case c == 11:
		return '*'
	case c == 12:
		return '#'
	}
	return 0
}

// appendDigits adds the BCD digits, low nibble first, with the ST code
// (15) at the end when st is true. It returns the result and whether
// the number of codes is odd.
func appendDigits(b []byte, digits string, st bool) ([]byte, bool, error) {
	codes := make([]byte, 0, len(digits)+1)
	for i := range len(digits) {
		c, ok := digitCode(digits[i])
		if !ok {
			return b, false, fmt.Errorf("%w: digit %q", ErrFormat, digits[i])
		}
		codes = append(codes, c)
	}
	if st {
		codes = append(codes, 15)
	}
	for i := 0; i < len(codes); i += 2 {
		v := codes[i]
		if i+1 < len(codes) {
			v |= codes[i+1] << 4
		}
		b = append(b, v)
	}
	return b, len(codes)%2 == 1, nil
}

// readDigits reads BCD digits. It returns the digits and whether the ST
// code ends them.
func readDigits(b []byte, odd bool) (string, bool) {
	var sb strings.Builder
	n := len(b) * 2
	if odd && n > 0 {
		n--
	}
	for i := range n {
		c := b[i/2] & 0x0f
		if i%2 == 1 {
			c = b[i/2] >> 4
		}
		if c == 15 {
			return sb.String(), true
		}
		if d := codeDigit(c); d != 0 {
			sb.WriteByte(d)
		}
	}
	return sb.String(), false
}

// AppendCalled encodes a called party number.
func (n Number) AppendCalled(b []byte) ([]byte, error) {
	at := len(b)
	// Internal network number: 0 (routing to an internal number allowed).
	b = append(b, n.Nature&0x7f, (n.Plan&7)<<4)
	b, odd, err := appendDigits(b, n.Digits, n.Complete)
	if odd {
		b[at] |= 0x80
	}
	return b, err
}

// AppendCalling encodes a calling party number. The network provides
// and screens it.
func (n Number) AppendCalling(b []byte) ([]byte, error) {
	at := len(b)
	o2 := (n.Plan&7)<<4 | 3 // screening: network provided
	if n.Restricted {
		o2 |= 1 << 2
	}
	b = append(b, n.Nature&0x7f, o2)
	b, odd, err := appendDigits(b, n.Digits, false)
	if odd {
		b[at] |= 0x80
	}
	return b, err
}

// ParseNumber reads a called or calling party number.
func ParseNumber(b []byte) (Number, error) {
	if len(b) < 2 {
		return Number{}, ErrShort
	}
	n := Number{Nature: b[0] & 0x7f, Plan: b[1] >> 4 & 7, Restricted: b[1]>>2&3 == 1}
	n.Digits, n.Complete = readDigits(b[2:], b[0]&0x80 != 0)
	return n, nil
}

// Cause is a cause indicators parameter (Q.850).
type Cause struct {
	Value    uint8 // the cause value, for example 16 (normal clearing)
	Location uint8 // 0 user, 1 private network serving the local user, 2 public network ...
}

// Append encodes the cause with the ITU-T coding standard.
func (c Cause) Append(b []byte) []byte {
	return append(b, 0x80|c.Location&0x0f, 0x80|c.Value&0x7f)
}

// ParseCause reads a cause indicators parameter.
func ParseCause(b []byte) (Cause, error) {
	if len(b) < 2 {
		return Cause{}, ErrShort
	}
	c := Cause{Location: b[0] & 0x0f}
	i := 1
	if b[0]&0x80 == 0 {
		i++ // the recommendation octet
	}
	if i >= len(b) {
		return c, ErrShort
	}
	c.Value = b[i] & 0x7f
	return c, nil
}

// The transmission medium requirements of an IAM (Q.763 3.54).
const (
	TMRSpeech uint8 = 0 // speech
	TMR64k    uint8 = 2 // 64 kbit/s unrestricted (data)
	TMR3k1    uint8 = 3 // 3.1 kHz audio
)

// The events of a CPG (Q.763 3.21).
const (
	EventAlerting uint8 = 1
	EventProgress uint8 = 2
)

// Setup is the content of an IAM that D-PBX uses.
type Setup struct {
	Called  Number
	Calling *Number // nil if the IAM has none
	TMR     uint8   // the transmission medium requirement
	// Category is the calling party category; 10 is an ordinary
	// subscriber.
	Category uint8
}

// NewIAM makes an IAM.
func NewIAM(cic uint16, c Setup) (Message, error) {
	called, err := c.Called.AppendCalled(nil)
	if err != nil {
		return Message{}, err
	}
	cat := c.Category
	if cat == 0 {
		cat = 10
	}
	m := Message{CIC: cic, Type: IAM,
		// Nature of connection: no satellite, no continuity check,
		// no echo control device. Forward call indicators: ISUP all
		// the way, ISUP preferred, ISDN access at the origin.
		Fixed:    []byte{0x00, 0x20, 0x01, cat, c.TMR},
		Variable: [][]byte{called}}
	if c.Calling != nil {
		v, err := c.Calling.AppendCalling(nil)
		if err != nil {
			return Message{}, err
		}
		m.Optional = append(m.Optional, Param{ParamCallingNumber, v})
	}
	return m, nil
}

// ParseIAM reads the content of an IAM.
func ParseIAM(m Message) (Setup, error) {
	if m.Type != IAM || len(m.Fixed) != 5 || len(m.Variable) != 1 {
		return Setup{}, ErrFormat
	}
	c := Setup{Category: m.Fixed[3], TMR: m.Fixed[4]}
	var err error
	if c.Called, err = ParseNumber(m.Variable[0]); err != nil {
		return c, err
	}
	if v := m.Get(ParamCallingNumber); v != nil {
		n, err := ParseNumber(v)
		if err == nil {
			c.Calling = &n
		}
	}
	return c, nil
}

// NewACM makes an ACM. Backward call indicators: charge, subscriber
// free, ordinary subscriber, ISUP all the way, ISDN access.
func NewACM(cic uint16) Message {
	return Message{CIC: cic, Type: ACM, Fixed: []byte{0x16, 0x14}}
}

// NewREL makes a REL with a cause.
func NewREL(cic uint16, cause uint8) Message {
	return Message{CIC: cic, Type: REL, Variable: [][]byte{Cause{Value: cause, Location: 2}.Append(nil)}}
}

// Simple makes a message with no parameters, for example ANM, RLC,
// RSC or BLO.
func Simple(cic uint16, t Type) Message { return Message{CIC: cic, Type: t} }

// GroupMsg makes a circuit group message (GRS, GRA, CGB, CGU, CGBA, CGUA)
// for the circuits cic to cic+n-1.
//
//   - status: one bit for each circuit, or nil for none (GRS).
//   - blockHW: for CGB and the others: true for hardware failure, false
//     for maintenance.
func GroupMsg(cic uint16, t Type, n int, status []bool, blockHW bool) Message {
	v := []byte{byte(n - 1)}
	if status != nil {
		bits := make([]byte, (n+7)/8)
		for i, s := range status[:n] {
			if s {
				bits[i/8] |= 1 << (i % 8)
			}
		}
		v = append(v, bits...)
	}
	m := Message{CIC: cic, Type: t, Variable: [][]byte{v}}
	if layouts[t].fixed == 1 {
		ind := byte(0)
		if blockHW {
			ind = 1
		}
		m.Fixed = []byte{ind}
	}
	return m
}

// ParseRange reads the range and status of a group message. It
// returns the number of circuits and their status bits (nil if the
// message has none).
func ParseRange(m Message) (int, []bool, error) {
	if len(m.Variable) != 1 || len(m.Variable[0]) < 1 {
		return 0, nil, ErrFormat
	}
	v := m.Variable[0]
	n := int(v[0]) + 1
	if n > 32 {
		return 0, nil, ErrFormat
	}
	if len(v) == 1 {
		return n, nil, nil
	}
	if len(v) < 1+(n+7)/8 {
		return 0, nil, ErrShort
	}
	st := make([]bool, n)
	for i := range n {
		st[i] = v[1+i/8]>>(i%8)&1 == 1
	}
	return n, st, nil
}

// Package q931 is the call control of the ISDN D channel (ITU-T
// Q.931): messages, information elements, and the call states of the
// user and the network side.
package q931

import (
	"errors"
	"fmt"
	"strings"
)

// Discriminator is the protocol discriminator of Q.931.
const Discriminator = 0x08

// Type is a message type.
type Type uint8

// The message types (Q.931 table 4-2).
const (
	MsgAlerting        Type = 0x01
	MsgCallProceeding  Type = 0x02
	MsgProgress        Type = 0x03
	MsgSetup           Type = 0x05
	MsgConnect         Type = 0x07
	MsgSetupAck        Type = 0x0d
	MsgConnectAck      Type = 0x0f
	MsgDisconnect      Type = 0x45
	MsgRestart         Type = 0x46
	MsgRelease         Type = 0x4d
	MsgRestartAck      Type = 0x4e
	MsgReleaseComplete Type = 0x5a
	MsgFacility        Type = 0x62 // Q.932
	MsgRegister        Type = 0x64 // Q.932: a call reference with no B channel, for supplementary services
	MsgNotify          Type = 0x6e
	MsgStatusEnquiry   Type = 0x75
	MsgInformation     Type = 0x7b
	MsgStatus          Type = 0x7d
)

// typeNames are the names of the message types, for the logs.
var typeNames = map[Type]string{MsgAlerting: "ALERTING", MsgCallProceeding: "CALL PROCEEDING", MsgProgress: "PROGRESS",
	MsgSetup: "SETUP", MsgConnect: "CONNECT", MsgSetupAck: "SETUP ACKNOWLEDGE", MsgConnectAck: "CONNECT ACKNOWLEDGE",
	MsgDisconnect: "DISCONNECT", MsgRestart: "RESTART", MsgRelease: "RELEASE", MsgRestartAck: "RESTART ACKNOWLEDGE",
	MsgReleaseComplete: "RELEASE COMPLETE", MsgNotify: "NOTIFY", MsgStatusEnquiry: "STATUS ENQUIRY",
	MsgInformation: "INFORMATION", MsgStatus: "STATUS", MsgFacility: "FACILITY", MsgRegister: "REGISTER"}

// String returns the name of the type.
func (t Type) String() string {
	if n, ok := typeNames[t]; ok {
		return n
	}
	return fmt.Sprintf("0x%02x", uint8(t))
}

// The information element identifiers (Q.931 table 4-3).
const (
	IEBearer       uint8 = 0x04
	IECause        uint8 = 0x08
	IECallState    uint8 = 0x14
	IEFacility     uint8 = 0x1c // Q.932: ROSE components of supplementary services
	IEChannel      uint8 = 0x18
	IEProgress     uint8 = 0x1e
	IEDisplay      uint8 = 0x28
	IECalling      uint8 = 0x6c
	IECalled       uint8 = 0x70
	IELowLayer     uint8 = 0x7c // low layer compatibility
	IEUserUser     uint8 = 0x7e // user-user information
	IERestart      uint8 = 0x79
	IESendComplete uint8 = 0xa1 // a single octet element
)

// IE is an information element. A single octet element has no Data.
type IE struct {
	ID   uint8
	Data []byte
}

// Message is one Q.931 message.
type Message struct {
	CRLen   int    // the length of the call reference: 1 (basic rate) or 2 (primary rate)
	CR      uint16 // the call reference value; 0 is the global call reference
	FromDst bool   // the flag: the sender did not make the call reference
	Type    Type
	IEs     []IE
	// H225 tells that the user-user element has a length of 2 octets,
	// as in H.225.0 (H.323 call signals).
	H225 bool
}

// The errors of Decode.
var (
	ErrShort  = errors.New("q931: message too short")
	ErrFormat = errors.New("q931: bad message")
)

// Get returns the data of the first element with the ID, or nil.
func (m *Message) Get(id uint8) []byte {
	for _, ie := range m.IEs {
		if ie.ID == id {
			if ie.Data == nil {
				return []byte{}
			}
			return ie.Data
		}
	}
	return nil
}

// Add adds an element and returns the message.
func (m *Message) Add(id uint8, data []byte) *Message {
	m.IEs = append(m.IEs, IE{ID: id, Data: data})
	return m
}

// Append adds the encoded message to b.
func (m Message) Append(b []byte) []byte {
	b = append(b, Discriminator, byte(m.CRLen))
	var flag byte
	if m.FromDst {
		flag = 0x80
	}
	if m.CRLen == 2 {
		b = append(b, flag|byte(m.CR>>8&0x7f), byte(m.CR))
	} else {
		b = append(b, flag|byte(m.CR&0x7f))
	}
	b = append(b, byte(m.Type))
	for _, ie := range m.IEs {
		if ie.ID&0x80 != 0 {
			b = append(b, ie.ID)
			continue
		}
		if m.H225 && ie.ID == IEUserUser {
			b = append(b, ie.ID, byte(len(ie.Data)>>8), byte(len(ie.Data)))
		} else {
			b = append(b, ie.ID, byte(len(ie.Data)))
		}
		b = append(b, ie.Data...)
	}
	return b
}

// Decode reads a message. The data of the elements point into b.
func Decode(b []byte) (Message, error) { return decode(b, false) }

// DecodeH225 reads an H.225.0 message: the user-user element has a
// length of 2 octets. The data of the elements point into b.
func DecodeH225(b []byte) (Message, error) { return decode(b, true) }

// decode reads a message.
//
//   - b: the message.
//   - h225: true when the user-user element has a length of 2 octets.
func decode(b []byte, h225 bool) (Message, error) {
	if len(b) < 3 {
		return Message{}, ErrShort
	}
	if b[0] != Discriminator {
		return Message{}, fmt.Errorf("%w: protocol discriminator 0x%02x", ErrFormat, b[0])
	}
	m := Message{CRLen: int(b[1] & 0x0f), H225: h225}
	if m.CRLen > 2 || len(b) < 3+m.CRLen {
		return m, ErrFormat
	}
	cr := b[2 : 2+m.CRLen]
	if m.CRLen > 0 {
		m.FromDst = cr[0]&0x80 != 0
		for i, v := range cr {
			if i == 0 {
				v &= 0x7f
			}
			m.CR = m.CR<<8 | uint16(v)
		}
	}
	m.Type = Type(b[2+m.CRLen])
	for i := 3 + m.CRLen; i < len(b); {
		id := b[i]
		if id&0x80 != 0 {
			m.IEs = append(m.IEs, IE{ID: id})
			i++
			continue
		}
		hdr := 2
		if h225 && id == IEUserUser {
			hdr = 3
		}
		if i+hdr > len(b) {
			return m, fmt.Errorf("%w: element 0x%02x", ErrFormat, id)
		}
		n := int(b[i+1])
		if hdr == 3 {
			n = n<<8 | int(b[i+2])
		}
		if i+hdr+n > len(b) {
			return m, fmt.Errorf("%w: element 0x%02x", ErrFormat, id)
		}
		m.IEs = append(m.IEs, IE{ID: id, Data: b[i+hdr : i+hdr+n]})
		i += hdr + n
	}
	return m, nil
}

// The information transfer capabilities of a bearer.
const (
	TransferSpeech  uint8 = 0x00
	TransferDigital uint8 = 0x08 // unrestricted digital information (UDI)
	TransferAudio   uint8 = 0x10 // 3.1 kHz audio
)

// The layer 1 protocols of a bearer capability or a low layer
// compatibility (octet 5).
const (
	Layer1V110 uint8 = 0x01 // V.110 or X.30 rate adaption
	Layer1ULaw uint8 = 0x02 // G.711 µ-law
	Layer1ALaw uint8 = 0x03 // G.711 A-law
	Layer1V120 uint8 = 0x08 // V.120 rate adaption
)

// Bearer is a bearer capability element. The same layout is in a low
// layer compatibility element.
type Bearer struct {
	Transfer uint8 // TransferSpeech, TransferDigital or TransferAudio
	ULaw     bool  // the G.711 law of speech and audio: true µ-law, false A-law
	// Layer1 is the layer 1 protocol (Layer1V110, Layer1V120 and the
	// other codes); 0 if the element has none.
	Layer1 uint8
	// Async tells that the user data is asynchronous (octet 5a). Only
	// rate adaption has it.
	Async bool
	// Rate is the user rate in bit/s (octet 5a); 0 if not given.
	Rate int
}

// userRates are the user rates of octet 5a, in bit/s, by code (Q.931
// table 4-6). Code 0 tells that the rate is in the bits of the rate
// adaption, and the codes for split rates are not in the table.
var userRates = map[uint8]int{
	0x01: 600, 0x02: 1200, 0x03: 2400, 0x04: 3600, 0x05: 4800,
	0x06: 7200, 0x07: 8000, 0x08: 9600, 0x09: 14400, 0x0a: 16000,
	0x0b: 19200, 0x0c: 32000, 0x0d: 38400, 0x0e: 48000, 0x0f: 56000,
	0x1f: 12000,
}

// Append encodes the bearer capability: circuit mode, 64 kbit/s, and
// G.711 for speech and audio.
func (bc Bearer) Append(b []byte) []byte {
	b = append(b, 0x80|bc.Transfer, 0x90)
	if bc.Transfer == TransferDigital {
		return b
	}
	if bc.ULaw {
		return append(b, 0xa2)
	}
	return append(b, 0xa3)
}

// ParseBearer reads a bearer capability.
func ParseBearer(b []byte) (Bearer, error) {
	if len(b) < 2 {
		return Bearer{}, ErrShort
	}
	bc := Bearer{Transfer: b[0] & 0x1f}
	// Skip the octets of the rate (4a, 4b) to layer 1 (octet 5).
	for i := 1; i < len(b); i++ {
		if b[i]&0x60 != 0x20 { // not the layer 1 identification
			continue
		}
		bc.Layer1 = b[i] & 0x1f
		bc.ULaw = bc.Layer1 == Layer1ULaw
		// Bit 8 clear: octet 5a follows, with the synchronous or
		// asynchronous mode and the user rate.
		if b[i]&0x80 == 0 && i+1 < len(b) {
			bc.Async = b[i+1]&0x40 != 0
			bc.Rate = userRates[b[i+1]&0x1f]
		}
		break
	}
	return bc, nil
}

// DataProtocol returns the name of the protocol of a data call on the
// B channel, as the media bus gives it to a worker: "v110 <rate>
// async", "v110 <rate> sync", "v120", or "" when the element tells no
// rate adaption (usually X.75 or HDLC framing).
func (bc Bearer) DataProtocol() string {
	switch bc.Layer1 {
	case Layer1V110:
		mode := "sync"
		if bc.Async {
			mode = "async"
		}
		return fmt.Sprintf("v110 %d %s", bc.Rate, mode)
	case Layer1V120:
		return "v120"
	}
	return ""
}

// Channel is a channel identification element.
type Channel struct {
	Exclusive bool // only this channel; false: preferred
	Number    int  // the B channel; 0 for any
	// DChannel tells that the call has no B channel: a call
	// independent signalling connection on the D channel (Q.931
	// 4.5.13, ECMA-165 7.3).
	DChannel bool
}

// Append encodes the channel identification.
//
//   - pri: the format of a primary rate interface.
func (c Channel) Append(b []byte, pri bool) []byte {
	var o3 byte = 0x80
	if c.Exclusive {
		o3 |= 0x08
	}
	if pri {
		o3 |= 0x20
	}
	if c.DChannel {
		return append(b, o3|0x0c) // exclusive, the D channel, no B channel
	}
	if !pri {
		switch {
		case c.Number == 1 || c.Number == 2:
			return append(b, o3|byte(c.Number))
		default:
			return append(b, o3|3) // any channel
		}
	}
	if c.Number == 0 {
		return append(b, o3|3)
	}
	// As indicated in the next octets: CCITT coding, a channel
	// number, B channel units.
	return append(b, o3|1, 0x83, 0x80|byte(c.Number))
}

// ParseChannel reads a channel identification.
func ParseChannel(b []byte) (Channel, error) {
	if len(b) < 1 {
		return Channel{}, ErrShort
	}
	c := Channel{Exclusive: b[0]&0x08 != 0, DChannel: b[0]&0x04 != 0}
	if c.DChannel {
		return c, nil
	}
	sel := b[0] & 3
	if b[0]&0x20 == 0 { // basic rate
		if sel == 1 || sel == 2 {
			c.Number = int(sel)
		}
		return c, nil
	}
	if sel != 1 {
		return c, nil
	}
	i := 1
	if b[0]&0x40 != 0 { // an interface identifier
		for i < len(b) && b[i]&0x80 == 0 {
			i++
		}
		i++
	}
	// Octet 3.2, then the channel number in 3.3.
	if i+1 >= len(b) {
		return c, ErrShort
	}
	c.Number = int(b[i+1] & 0x7f)
	return c, nil
}

// The types of number.
const (
	NumUnknown       uint8 = 0
	NumInternational uint8 = 1
	NumNational      uint8 = 2
	NumSubscriber    uint8 = 4
)

// Number is a called or calling party number.
type Number struct {
	Digits     string // IA5 digits, and * and #
	Type       uint8  // the type of number
	Plan       uint8  // the numbering plan: 1 ISDN (E.164)
	Restricted bool   // a calling number that is not for presentation
}

// AppendCalled encodes a called party number.
func (n Number) AppendCalled(b []byte) []byte {
	return append(append(b, 0x80|n.Type<<4|n.Plan&0x0f), n.Digits...)
}

// AppendCalling encodes a calling party number, provided by the user
// and not screened.
func (n Number) AppendCalling(b []byte) []byte {
	pres := byte(0)
	if n.Restricted {
		pres = 1
	}
	return append(append(b, n.Type<<4|n.Plan&0x0f, 0x80|pres<<5), n.Digits...)
}

// ParseNumber reads a called or calling party number.
func ParseNumber(b []byte) (Number, error) {
	if len(b) < 1 {
		return Number{}, ErrShort
	}
	n := Number{Type: b[0] >> 4 & 7, Plan: b[0] & 0x0f}
	i := 1
	if b[0]&0x80 == 0 && len(b) > 1 { // octet 3a
		n.Restricted = b[1]>>5&3 == 1
		i = 2
	}
	var sb strings.Builder
	for _, c := range b[i:] {
		if c >= '0' && c <= '9' || c == '*' || c == '#' {
			sb.WriteByte(c)
		}
	}
	n.Digits = sb.String()
	return n, nil
}

// Cause is a cause element (Q.850).
type Cause struct {
	Value    uint8
	Location uint8 // 0 user, 1 private network of the local user, 2 public network of the local user ...
}

// Append encodes the cause with the ITU-T coding standard.
func (c Cause) Append(b []byte) []byte { return append(b, 0x80|c.Location&0x0f, 0x80|c.Value&0x7f) }

// ParseCause reads a cause.
func ParseCause(b []byte) (Cause, error) {
	if len(b) < 2 {
		return Cause{}, ErrShort
	}
	c := Cause{Location: b[0] & 0x0f}
	i := 1
	if b[0]&0x80 == 0 {
		i++
	}
	if i >= len(b) {
		return c, ErrShort
	}
	c.Value = b[i] & 0x7f
	return c, nil
}

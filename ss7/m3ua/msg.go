// Package m3ua encodes and decodes the messages of M3UA, the MTP3 User
// Adaptation Layer of SIGTRAN (RFC 4666). M3UA carries the messages of
// SS7 user parts, for example ISUP, over SCTP between IP nodes.
package m3ua

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Version is the M3UA version of the common header.
const Version = 1

// The message classes (RFC 4666 section 3.1.3).
const (
	ClassMGMT  uint8 = 0 // management
	ClassXFER  uint8 = 1 // transfer
	ClassSSNM  uint8 = 2 // SS7 signalling network management
	ClassASPSM uint8 = 3 // ASP state maintenance
	ClassASPTM uint8 = 4 // ASP traffic maintenance
	ClassRKM   uint8 = 9 // routing key management
)

// Type is a message class and type together, for example TypeData.
type Type uint16

// The message types that D-PBX uses.
const (
	TypeError    Type = Type(ClassMGMT)<<8 | 0
	TypeNotify   Type = Type(ClassMGMT)<<8 | 1
	TypeData     Type = Type(ClassXFER)<<8 | 1
	TypeDUNA     Type = Type(ClassSSNM)<<8 | 1 // destination unavailable
	TypeDAVA     Type = Type(ClassSSNM)<<8 | 2 // destination available
	TypeDAUD     Type = Type(ClassSSNM)<<8 | 3 // destination state audit
	TypeSCON     Type = Type(ClassSSNM)<<8 | 4 // signalling congestion
	TypeDUPU     Type = Type(ClassSSNM)<<8 | 5 // destination user part unavailable
	TypeDRST     Type = Type(ClassSSNM)<<8 | 6 // destination restricted
	TypeASPUp    Type = Type(ClassASPSM)<<8 | 1
	TypeASPDown  Type = Type(ClassASPSM)<<8 | 2
	TypeBeat     Type = Type(ClassASPSM)<<8 | 3
	TypeASPUpAck Type = Type(ClassASPSM)<<8 | 4
	TypeASPDnAck Type = Type(ClassASPSM)<<8 | 5
	TypeBeatAck  Type = Type(ClassASPSM)<<8 | 6
	TypeASPAc    Type = Type(ClassASPTM)<<8 | 1
	TypeASPIa    Type = Type(ClassASPTM)<<8 | 2
	TypeASPAcAck Type = Type(ClassASPTM)<<8 | 3
	TypeASPIaAck Type = Type(ClassASPTM)<<8 | 4
)

// Class returns the message class of t.
func (t Type) Class() uint8 { return uint8(t >> 8) }

// String returns the name of the type, for logs.
func (t Type) String() string {
	if n, ok := typeNames[t]; ok {
		return n
	}
	return fmt.Sprintf("class %d type %d", t>>8, t&0xff)
}

// typeNames are the names of the known types.
var typeNames = map[Type]string{
	TypeError: "ERR", TypeNotify: "NTFY", TypeData: "DATA",
	TypeDUNA: "DUNA", TypeDAVA: "DAVA", TypeDAUD: "DAUD", TypeSCON: "SCON", TypeDUPU: "DUPU", TypeDRST: "DRST",
	TypeASPUp: "ASPUP", TypeASPDown: "ASPDN", TypeBeat: "BEAT", TypeASPUpAck: "ASPUP ACK", TypeASPDnAck: "ASPDN ACK", TypeBeatAck: "BEAT ACK",
	TypeASPAc: "ASPAC", TypeASPIa: "ASPIA", TypeASPAcAck: "ASPAC ACK", TypeASPIaAck: "ASPIA ACK",
}

// The parameter tags (RFC 4666 sections 3.2 and 3.3).
const (
	TagInfoString     uint16 = 0x0004
	TagRoutingContext uint16 = 0x0006
	TagDiagnostic     uint16 = 0x0007
	TagHeartbeat      uint16 = 0x0009
	TagTrafficMode    uint16 = 0x000b
	TagErrorCode      uint16 = 0x000c
	TagStatus         uint16 = 0x000d
	TagASPID          uint16 = 0x0011
	TagAffectedPC     uint16 = 0x0012
	TagCorrelationID  uint16 = 0x0013
	TagNetworkApp     uint16 = 0x0200
	TagUserCause      uint16 = 0x0204
	TagCongestion     uint16 = 0x0205
	TagConcernedDest  uint16 = 0x0206
	TagProtocolData   uint16 = 0x0210
)

// The traffic mode types.
const (
	TrafficOverride  uint32 = 1
	TrafficLoadshare uint32 = 2
	TrafficBroadcast uint32 = 3
)

// The error codes of ERR (RFC 4666 section 3.8.1) that D-PBX sends.
const (
	ErrInvalidVersion      uint32 = 0x01
	ErrUnsupportedClass    uint32 = 0x03
	ErrUnsupportedType     uint32 = 0x04
	ErrUnexpectedMessage   uint32 = 0x06
	ErrProtocolError       uint32 = 0x07
	ErrInvalidStreamID     uint32 = 0x09
	ErrRefusedMgmtBlocking uint32 = 0x0d
	ErrInvalidRoutingCtx   uint32 = 0x19
	ErrNoConfiguredAS      uint32 = 0x1a
	ErrInvalidParameterVal uint32 = 0x11
	ErrMissingParameter    uint32 = 0x16
	ErrDestStatusUnknown   uint32 = 0x1b
)

// headerLen is the length of the common header.
const headerLen = 8

// MaxLen is the longest message that Decode accepts.
const MaxLen = 64 << 10

// Errors of Decode.
var (
	ErrShort   = errors.New("m3ua: message too short")
	ErrVersion = errors.New("m3ua: unsupported version")
	ErrLength  = errors.New("m3ua: bad length")
)

// Param is one parameter: a tag and its value, with no padding.
type Param struct {
	Tag   uint16
	Value []byte
}

// Message is one M3UA message.
type Message struct {
	Type   Type
	Params []Param
}

// Get returns the value of the first parameter with a tag.
func (m *Message) Get(tag uint16) ([]byte, bool) {
	for _, p := range m.Params {
		if p.Tag == tag {
			return p.Value, true
		}
	}
	return nil, false
}

// Uint32 returns the first 32-bit value of a parameter, for example
// the first routing context.
func (m *Message) Uint32(tag uint16) (uint32, bool) {
	v, ok := m.Get(tag)
	if !ok || len(v) < 4 {
		return 0, false
	}
	return binary.BigEndian.Uint32(v), true
}

// Add adds a parameter and returns m.
func (m *Message) Add(tag uint16, value []byte) *Message {
	m.Params = append(m.Params, Param{Tag: tag, Value: value})
	return m
}

// AddUint32 adds a parameter with 32-bit values, for example routing
// contexts, and returns m.
func (m *Message) AddUint32(tag uint16, values ...uint32) *Message {
	v := make([]byte, 4*len(values))
	for i, x := range values {
		binary.BigEndian.PutUint32(v[4*i:], x)
	}
	return m.Add(tag, v)
}

// Append appends the encoded message to b.
func (m *Message) Append(b []byte) []byte {
	start := len(b)
	b = append(b, Version, 0, byte(m.Type>>8), byte(m.Type), 0, 0, 0, 0)
	for _, p := range m.Params {
		b = binary.BigEndian.AppendUint16(b, p.Tag)
		b = binary.BigEndian.AppendUint16(b, uint16(4+len(p.Value)))
		b = append(b, p.Value...)
		for len(b)%4 != start%4 {
			b = append(b, 0) // pad to 4 bytes
		}
	}
	binary.BigEndian.PutUint32(b[start+4:], uint32(len(b)-start))
	return b
}

// Decode decodes one message. The parameter values point into b.
func Decode(b []byte) (*Message, error) {
	if len(b) < headerLen {
		return nil, ErrShort
	}
	if b[0] != Version {
		return nil, ErrVersion
	}
	n := binary.BigEndian.Uint32(b[4:])
	if n < headerLen || n > uint32(len(b)) || n > MaxLen {
		return nil, ErrLength
	}
	m := &Message{Type: Type(b[2])<<8 | Type(b[3])}
	for p := b[headerLen:n]; len(p) > 0; {
		if len(p) < 4 {
			return nil, ErrLength
		}
		l := int(binary.BigEndian.Uint16(p[2:]))
		if l < 4 || l > len(p) {
			return nil, ErrLength
		}
		m.Params = append(m.Params, Param{Tag: binary.BigEndian.Uint16(p), Value: p[4:l]})
		l = (l + 3) &^ 3
		if l > len(p) {
			l = len(p) // the last parameter can omit its padding
		}
		p = p[l:]
	}
	return m, nil
}

// ProtocolData is the Protocol Data parameter of a DATA message: an
// MTP3 message with its routing label (RFC 4666 section 3.3.1).
type ProtocolData struct {
	OPC  uint32 // the originating point code
	DPC  uint32 // the destination point code
	SI   uint8  // the service indicator: 5 is ISUP, 3 is SCCP
	NI   uint8  // the network indicator: 0 international, 2 national
	MP   uint8  // the message priority
	SLS  uint8  // the signalling link selection
	Data []byte // the user part message
}

// The service indicators of MTP3 users.
const (
	SISCCP uint8 = 3
	SITUP  uint8 = 4
	SIISUP uint8 = 5
)

// Append appends the value of the parameter to b.
func (d ProtocolData) Append(b []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, d.OPC)
	b = binary.BigEndian.AppendUint32(b, d.DPC)
	b = append(b, d.SI, d.NI, d.MP, d.SLS)
	return append(b, d.Data...)
}

// ParseProtocolData decodes the value of a Protocol Data parameter.
// Data points into v.
func ParseProtocolData(v []byte) (ProtocolData, error) {
	if len(v) < 12 {
		return ProtocolData{}, ErrShort
	}
	return ProtocolData{OPC: binary.BigEndian.Uint32(v), DPC: binary.BigEndian.Uint32(v[4:]),
		SI: v[8], NI: v[9], MP: v[10], SLS: v[11], Data: v[12:]}, nil
}

// NewData makes a DATA message.
//
//   - rc: the routing context; 0 for none.
//   - d: the MTP3 message.
func NewData(rc uint32, d ProtocolData) *Message {
	m := &Message{Type: TypeData}
	if rc != 0 {
		m.AddUint32(TagRoutingContext, rc)
	}
	return m.Add(TagProtocolData, d.Append(nil))
}

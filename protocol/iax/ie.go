package iax

import (
	"encoding/binary"
	"errors"
)

// The information elements (RFC 5456 section 8.6).
const (
	IECalledNumber  = 1
	IECallingNumber = 2
	IECallingANI    = 3
	IECallingName   = 4
	IECalledContext = 5
	IEUsername      = 6
	IEPassword      = 7
	IECapability    = 8 // 4 bytes: the formats that the sender can use
	IEFormat        = 9 // 4 bytes: the format that the sender wants
	IELanguage      = 10
	IEVersion       = 11 // 2 bytes: 2
	IEDNID          = 13
	IEAuthMethods   = 14 // 2 bytes: AuthPlain, AuthMD5, AuthRSA
	IEChallenge     = 15
	IEMD5Result     = 16
	IEApparentAddr  = 18
	IERefresh       = 19 // 2 bytes: seconds
	IECause         = 22
	IEMsgCount      = 24
	IEAutoAnswer    = 25 // no data: the phone answers at once
	IEDateTime      = 31 // 4 bytes
	IECallingPres   = 38
	IECauseCode     = 42 // 1 byte: the Q.850 cause
	IECallToken     = 54
	IECapability2   = 55 // 1 byte version 0, then 8 bytes
	IEFormat2       = 56 // 1 byte version 0, then 8 bytes
)

// The authentication methods of IEAuthMethods.
const (
	AuthPlain = 0x01
	AuthMD5   = 0x02
	AuthRSA   = 0x04
)

// ErrBadIE tells that the information elements of a frame are not
// valid.
var ErrBadIE = errors.New("iax: bad information element")

// IEs are the information elements of a frame, in order.
type IEs []IE

// IE is one information element.
type IE struct {
	ID   uint8
	Data []byte // a part of the packet after ParseIEs
}

// ParseIEs decodes the information elements of a frame. The data of
// each element refers to b.
func ParseIEs(b []byte) (IEs, error) {
	var ies IEs
	for len(b) > 0 {
		if len(b) < 2 || len(b) < 2+int(b[1]) {
			return nil, ErrBadIE
		}
		n := int(b[1])
		ies = append(ies, IE{ID: b[0], Data: b[2 : 2+n]})
		b = b[2+n:]
	}
	return ies, nil
}

// Append encodes the elements at the end of b. An element of more than
// 255 bytes is cut.
func (ies IEs) Append(b []byte) []byte {
	for _, ie := range ies {
		d := ie.Data
		if len(d) > 255 {
			d = d[:255]
		}
		b = append(b, ie.ID, byte(len(d)))
		b = append(b, d...)
	}
	return b
}

// Get returns the data of the first element with an ID.
func (ies IEs) Get(id uint8) ([]byte, bool) {
	for _, ie := range ies {
		if ie.ID == id {
			return ie.Data, true
		}
	}
	return nil, false
}

// Str returns the first element with an ID as a string, or "".
func (ies IEs) Str(id uint8) string {
	d, _ := ies.Get(id)
	return string(d)
}

// Uint returns the first element with an ID as a big-endian number of
// 1, 2, 4 or 8 bytes, or 0.
func (ies IEs) Uint(id uint8) uint64 {
	d, _ := ies.Get(id)
	switch len(d) {
	case 1:
		return uint64(d[0])
	case 2:
		return uint64(binary.BigEndian.Uint16(d))
	case 4:
		return uint64(binary.BigEndian.Uint32(d))
	case 8:
		return binary.BigEndian.Uint64(d)
	}
	return 0
}

// Formats returns the formats of an IEFormat or IECapability element,
// and of its 64-bit form (IEFormat2, IECapability2) if it is present.
//
//   - id: IEFormat or IECapability.
func (ies IEs) Formats(id uint8) uint64 {
	id2 := uint8(IEFormat2)
	if id == IECapability {
		id2 = IECapability2
	}
	if d, ok := ies.Get(id2); ok && len(d) == 9 {
		return binary.BigEndian.Uint64(d[1:])
	}
	return ies.Uint(id)
}

// AddStr adds a string element.
func (ies IEs) AddStr(id uint8, s string) IEs { return append(ies, IE{ID: id, Data: []byte(s)}) }

// AddU8 adds a 1-byte element.
func (ies IEs) AddU8(id uint8, v uint8) IEs { return append(ies, IE{ID: id, Data: []byte{v}}) }

// AddU16 adds a 2-byte element.
func (ies IEs) AddU16(id uint8, v uint16) IEs {
	return append(ies, IE{ID: id, Data: binary.BigEndian.AppendUint16(nil, v)})
}

// AddU32 adds a 4-byte element.
func (ies IEs) AddU32(id uint8, v uint32) IEs {
	return append(ies, IE{ID: id, Data: binary.BigEndian.AppendUint32(nil, v)})
}

// AddFormats adds a format element in its 32-bit and its 64-bit form.
//
//   - id: IEFormat or IECapability.
func (ies IEs) AddFormats(id uint8, v uint64) IEs {
	id2 := uint8(IEFormat2)
	if id == IECapability {
		id2 = IECapability2
	}
	ies = ies.AddU32(id, uint32(v))
	return append(ies, IE{ID: id2, Data: binary.BigEndian.AppendUint64([]byte{0}, v)})
}

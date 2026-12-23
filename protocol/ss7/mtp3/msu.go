package mtp3

import (
	"errors"

	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
)

// ErrShortMSU tells that a message signal unit is too short.
var ErrShortMSU = errors.New("mtp3: message too short")

// labelLen returns the length of the routing label of a format: 4
// octets for ITU, 7 for ANSI.
func (f Format) labelLen() int {
	if f == ANSI {
		return 7
	}
	return 4
}

// AppendMSU adds the MTP3 message of d to b: the service information
// octet, the routing label and the data (Q.704 2.2). M2PA and MTP2
// carry this message.
func (f Format) AppendMSU(b []byte, d m3ua.ProtocolData) []byte {
	b = append(b, d.NI<<6|d.MP<<4&0x30|d.SI&0x0f)
	if f == ANSI {
		b = append(b, byte(d.DPC), byte(d.DPC>>8), byte(d.DPC>>16),
			byte(d.OPC), byte(d.OPC>>8), byte(d.OPC>>16), d.SLS)
	} else {
		// DPC (14 bits), OPC (14 bits), SLS (4 bits), low bits first.
		v := d.DPC&0x3fff | (d.OPC&0x3fff)<<14 | uint32(d.SLS&0x0f)<<28
		b = append(b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
	}
	return append(b, d.Data...)
}

// ParseMSU reads an MTP3 message. d.Data points into b.
func (f Format) ParseMSU(b []byte) (m3ua.ProtocolData, error) {
	if len(b) < 1+f.labelLen() {
		return m3ua.ProtocolData{}, ErrShortMSU
	}
	d := m3ua.ProtocolData{NI: b[0] >> 6, MP: b[0] >> 4 & 3, SI: b[0] & 0x0f}
	l := b[1:]
	if f == ANSI {
		d.DPC = uint32(l[0]) | uint32(l[1])<<8 | uint32(l[2])<<16
		d.OPC = uint32(l[3]) | uint32(l[4])<<8 | uint32(l[5])<<16
		d.SLS = l[6]
	} else {
		v := uint32(l[0]) | uint32(l[1])<<8 | uint32(l[2])<<16 | uint32(l[3])<<24
		d.DPC, d.OPC, d.SLS = v&0x3fff, v>>14&0x3fff, uint8(v>>28)
	}
	d.Data = b[1+f.labelLen():]
	return d, nil
}

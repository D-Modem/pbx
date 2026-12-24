// Package espa is the ESPA 4.4.4 protocol: the serial link between a
// nurse call or alarm system, a telephone system and a paging system.
//
// The link is ISO 1745 basic mode with one control station. The
// control station polls a station with "<address> ENQ". The polled
// station selects the station that gets its data with
// "<address> ENQ", sends the data blocks, and sends EOT. A block is
// SOH, the header (the type of block), STX, the records, ETX and the
// block check character (BCC). A record is a data identifier, US and
// the data. RS separates the records.
package espa

import (
	"errors"
	"fmt"
	"strings"
)

// The control characters of the protocol (IA5).
const (
	SOH = 0x01 // start of header
	STX = 0x02 // start of text
	ETX = 0x03 // end of text
	EOT = 0x04 // end of transmission
	ENQ = 0x05 // enquiry: after an address, a poll or a select
	ACK = 0x06 // positive answer
	NAK = 0x15 // negative answer; an error code can come before it
	RS  = 0x1e // record separator
	US  = 0x1f // unit separator
)

// The headers: the types of block.
const (
	HeaderCall      = "1" // a call to a pager
	HeaderStatus    = "2" // status information
	HeaderRequest   = "3" // a status request
	HeaderSubscribe = "4" // a call to a subscriber line
	HeaderOther     = "5" // other information, as the maker of the paging system sets
)

// The data identifiers of the records.
const (
	RecAddress = "1" // the call address: the pager or a group, at most 16 characters
	RecMessage = "2" // the display message, at most 128 characters
	RecBeep    = "3" // the beep coding, "1" to "9"
	RecType    = "4" // the call type (TypeReset, TypeSpeech, TypeStandard)
	RecCount   = "5" // the number of transmissions
	RecPrio    = "6" // the priority (PrioAlarm, PrioHigh, PrioNormal)
	RecStatus  = "7" // the call status (StatusBusy and the other statuses)
	RecSystem  = "8" // the system status: "1" is a transmitter failure
)

// The call types (RecType).
const (
	TypeReset    = "1" // cancel the call
	TypeSpeech   = "2" // a speech call
	TypeStandard = "3" // a standard call
)

// The priorities (RecPrio).
const (
	PrioAlarm  = "1" // an alarm (emergency)
	PrioHigh   = "2"
	PrioNormal = "3"
)

// The call statuses (RecStatus).
const (
	StatusBusy   = "1"
	StatusQueue  = "2" // in the queue
	StatusPaged  = "3"
	StatusAbsent = "4"
	StatusEnded  = "5" // the call is terminated
	StatusAck    = "6" // the called person acknowledged the call
	StatusSpeech = "7" // the speech channel is open
	StatusFault  = "8" // a fault indication
)

// The error codes before NAK.
const (
	ErrTransmission = '1' // a bad character or a bad BCC
	ErrBusy         = '2' // the station cannot take the transaction now
	ErrInvalid      = '3' // the station does not know the type or the content of the block
)

// The limits of the fields.
const (
	MaxAddress = 16
	MaxMessage = 128
	maxBlock   = 1024 // the longest block that the reader takes
)

// Record is one record of a block.
type Record struct {
	ID   string // the data identifier, for example RecAddress
	Data string
}

// Block is one data block: a transaction.
type Block struct {
	Header  string // the type of block, for example HeaderCall
	Records []Record
}

// Get returns the data of the first record with the identifier id; ""
// if the block has no such record.
func (b Block) Get(id string) string {
	for _, r := range b.Records {
		if r.ID == id {
			return r.Data
		}
	}
	return ""
}

// Encode returns the block with SOH, ETX and the BCC.
func (b Block) Encode() []byte {
	out := []byte{SOH}
	out = append(out, b.Header...)
	out = append(out, STX)
	for i, r := range b.Records {
		if i > 0 {
			out = append(out, RS)
		}
		out = append(out, r.ID...)
		out = append(out, US)
		out = append(out, r.Data...)
	}
	out = append(out, ETX)
	return append(out, BCC(out[1:]))
}

// BCC returns the block check character: the exclusive OR of the
// characters after SOH, ETX included.
func BCC(p []byte) byte {
	var x byte
	for _, c := range p {
		x ^= c
	}
	return x & 0x7f
}

// ErrBlock tells that a block does not have the form of ESPA 4.4.4.
var ErrBlock = errors.New("espa: bad block")

// Parse reads a block from its characters between SOH and ETX, both
// not included: the header, STX and the records.
func Parse(p []byte) (Block, error) {
	head, text, ok := strings.Cut(string(p), string(rune(STX)))
	if !ok || head == "" {
		return Block{}, fmt.Errorf("%w: no header", ErrBlock)
	}
	b := Block{Header: head}
	for rec := range strings.SplitSeq(text, string(rune(RS))) {
		if rec == "" {
			continue // a separator at the end
		}
		id, data, ok := strings.Cut(rec, string(rune(US)))
		if !ok || id == "" {
			return Block{}, fmt.Errorf("%w: record %q has no identifier", ErrBlock, rec)
		}
		b.Records = append(b.Records, Record{ID: id, Data: data})
	}
	return b, nil
}

// Text returns s in the characters that a block can carry: printable
// ASCII. It changes the other characters to "?" and cuts s to n
// characters.
func Text(s string, n int) string {
	var sb strings.Builder
	for _, r := range s {
		if sb.Len() == n {
			break
		}
		switch {
		case r == '\n' || r == '\t':
			sb.WriteByte(' ')
		case r >= 0x20 && r < 0x7f:
			sb.WriteRune(r)
		default:
			sb.WriteByte('?')
		}
	}
	return sb.String()
}

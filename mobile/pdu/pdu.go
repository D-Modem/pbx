package pdu

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrPDU tells that a PDU is too short or not valid.
var ErrPDU = errors.New("pdu: the PDU is not valid")

// The message types of the first octet (TP-MTI) of a received PDU.
const (
	TypeDeliver      = 0 // SMS-DELIVER: a message to the modem
	TypeSubmit       = 1 // SMS-SUBMIT: a message the modem keeps to send
	TypeStatusReport = 2 // SMS-STATUS-REPORT
)

// The alphabets of the data coding scheme.
const (
	GSM7 = iota
	Data8
	UCS2
)

// Message is a received SMS, or one part of a long message.
type Message struct {
	Type   int       // TypeDeliver, TypeSubmit or TypeStatusReport
	From   string    // the sender; "+" before an international number
	Time   time.Time // the time of the service centre
	Text   string    // the text; for 8-bit data, the octets in hex
	Ref    int       // the reference of a long message; 0 for one part
	Total  int       // the number of parts of a long message; 1 for one part
	Seq    int       // the number of this part, from 1
	Binary bool      // the text is 8-bit data, in hex
}

// reader reads the octets of a PDU.
type reader struct {
	b   []byte
	err bool
}

// next returns the next n octets, or nil when the PDU is too short.
func (r *reader) next(n int) []byte {
	if n < 0 || n > len(r.b) {
		r.err = true
		r.b = nil
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

// octet returns the next octet, or 0 when the PDU is too short.
func (r *reader) octet() int {
	if b := r.next(1); b != nil {
		return int(b[0])
	}
	return 0
}

// Decode reads a received PDU in hex, as AT+CMGR and AT+CMGL give it
// in PDU mode: the address of the service centre first.
func Decode(hexPDU string) (Message, error) {
	b, err := hex.DecodeString(strings.TrimSpace(hexPDU))
	if err != nil {
		return Message{}, fmt.Errorf("%w: %v", ErrPDU, err)
	}
	r := &reader{b: b}
	r.next(r.octet()) // the service centre
	first := r.octet()
	m := Message{Type: first & 3, Total: 1, Seq: 1}
	if m.Type != TypeDeliver {
		if r.err {
			return Message{}, ErrPDU
		}
		return m, nil // the caller only deletes these
	}
	m.From = address(r)
	r.octet() // TP-PID
	dcs := r.octet()
	m.Time = timestamp(r.next(7))
	udl := r.octet()
	ud := r.b
	if r.err {
		return Message{}, ErrPDU
	}
	alphabet := Alphabet(dcs)
	m.Binary = alphabet == Data8
	var udhLen int // in octets, with its length octet
	if first&0x40 != 0 && len(ud) > 0 {
		udhLen = int(ud[0]) + 1
		if udhLen > len(ud) {
			return Message{}, ErrPDU
		}
		m.Ref, m.Total, m.Seq = concat(ud[1:udhLen])
	}
	switch alphabet {
	case GSM7:
		fill := (7 - udhLen*8%7) % 7
		n := udl - (udhLen*8+fill)/7
		m.Text = text(unpack(ud[udhLen:], max(n, 0), fill))
	case UCS2:
		m.Text = fromUCS2(ud[udhLen:min(udl, len(ud))])
	default:
		m.Text = hex.EncodeToString(ud[udhLen:min(udl, len(ud))])
	}
	return m, nil
}

// Alphabet returns the alphabet of a data coding scheme (3GPP TS
// 23.038 section 4): GSM7, Data8 or UCS2.
func Alphabet(dcs int) int {
	switch {
	case dcs&0x80 == 0: // the general data coding groups (00xx and 01xx)
		switch (dcs >> 2) & 3 {
		case 1:
			return Data8
		case 2:
			return UCS2
		}
	case dcs&0xf0 == 0xe0: // message waiting, UCS-2
		return UCS2
	case dcs&0xf0 == 0xf0: // data coding and message class
		if dcs&4 != 0 {
			return Data8
		}
	}
	return GSM7
}

// concat reads the concatenation element of a user data header. It
// gives 0, 1, 1 for a header with no such element.
func concat(h []byte) (ref, total, seq int) {
	for len(h) >= 2 {
		iei, n := h[0], int(h[1])
		if 2+n > len(h) {
			break
		}
		v := h[2 : 2+n]
		switch {
		case iei == 0x00 && n == 3: // 8-bit reference
			return int(v[0]), int(v[1]), int(v[2])
		case iei == 0x08 && n == 4: // 16-bit reference
			return int(v[0])<<8 | int(v[1]), int(v[2]), int(v[3])
		}
		h = h[2+n:]
	}
	return 0, 1, 1
}

// address reads an originating address: length in digits, type and
// semi-octets, or 7-bit text for an alphanumeric sender.
func address(r *reader) string {
	n := r.octet()
	toa := r.octet()
	b := r.next((n + 1) / 2)
	if toa&0x70 == 0x50 { // alphanumeric, for example a bank name
		return text(unpack(b, n*4/7, 0))
	}
	s := semiOctets(b, n)
	if toa&0x70 == 0x10 && s != "" { // international
		return "+" + s
	}
	return s
}

// semiOctets reads n digits in swapped nibbles.
func semiOctets(b []byte, n int) string {
	const digits = "0123456789*#abc"
	out := make([]byte, 0, n)
	for _, v := range b {
		for _, d := range [2]byte{v & 0xf, v >> 4} {
			if len(out) < n && d < 0xf {
				out = append(out, digits[d])
			}
		}
	}
	return string(out)
}

// timestamp reads the time of the service centre: seven octets of
// swapped digits, the last one the zone in quarters of an hour.
func timestamp(b []byte) time.Time {
	if len(b) != 7 {
		return time.Time{}
	}
	d := func(v byte) int { return int(v&0xf)*10 + int(v>>4) }
	tz := int(b[6]&0x7)*10 + int(b[6]>>4)
	if b[6]&0x8 != 0 {
		tz = -tz
	}
	zone := time.FixedZone("", tz*15*60)
	return time.Date(2000+d(b[0]), time.Month(d(b[1])), d(b[2]), d(b[3]), d(b[4]), d(b[5]), 0, zone)
}

// Part is one PDU to send with AT+CMGS.
type Part struct {
	Hex string // the PDU in hex, with "00" for the default service centre
	Len int    // the length for AT+CMGS: the octets after the service centre
}

// The space in one message, and in one part of a long message, which
// has a user data header of 6 octets.
const (
	gsm7Single, gsm7Multi = 160, 153 // septets
	ucs2Single, ucs2Multi = 70, 67   // UTF-16 code units
)

// Encode makes the SMS-SUBMIT PDUs of a message. A long message gets
// more than one part, with a concatenation header.
//
//   - to: the number; "+" before an international number.
//   - body: the text. The GSM 7-bit alphabet is used when it can
//     encode all the text, else UCS-2.
//   - ref: the reference of a long message (0 to 255); the next
//     message must have another one.
func Encode(to, body string, ref byte) ([]Part, error) {
	da, err := encodeAddress(to)
	if err != nil {
		return nil, err
	}
	var chunks [][]byte // the user data of each part, without the header
	dcs := byte(0)
	if IsGSM7(body) {
		sep := septets(body)
		for _, c := range split(len(sep), gsm7Single, gsm7Multi, func(i int) bool { return sep[i-1] == esc }) {
			chunks = append(chunks, sep[c[0]:c[1]])
		}
	} else {
		dcs = 8
		u := ucs2(body)
		cuts := split(len(u)/2, ucs2Single, ucs2Multi, func(i int) bool {
			v := rune(u[2*i-2])<<8 | rune(u[2*i-1])
			return v >= 0xd800 && v < 0xdc00 // a high surrogate: keep the pair
		})
		for _, c := range cuts { // code units to octets
			chunks = append(chunks, u[2*c[0]:2*c[1]])
		}
	}
	parts := make([]Part, 0, len(chunks))
	for i, c := range chunks {
		first := byte(0x01) // SMS-SUBMIT, no validity period
		var udh []byte
		if len(chunks) > 1 {
			first |= 0x40
			udh = []byte{5, 0x00, 3, ref, byte(len(chunks)), byte(i + 1)}
		}
		pdu := append([]byte{0x00, first, 0x00}, da...) // SMSC, first octet, TP-MR
		pdu = append(pdu, 0x00, dcs)                    // TP-PID, TP-DCS
		if dcs == 0 {
			fill := 0
			if len(udh) > 0 {
				fill = (7 - len(udh)*8%7) % 7
			}
			udl := len(c) + (len(udh)*8+fill)/7
			pdu = append(pdu, byte(udl))
			pdu = append(pdu, udh...)
			pdu = append(pdu, pack(c, fill)...)
		} else {
			pdu = append(pdu, byte(len(udh)+len(c)))
			pdu = append(pdu, udh...)
			pdu = append(pdu, c...)
		}
		parts = append(parts, Part{Hex: strings.ToUpper(hex.EncodeToString(pdu)), Len: len(pdu) - 1})
	}
	return parts, nil
}

// split cuts n units into chunks, and returns the start and end of
// each: one chunk of up to single units, or chunks of up to multi.
// keep(i) tells that a cut before unit i would split a pair (an escape
// and its character, or a surrogate pair).
func split(n, single, multi int, keep func(i int) bool) [][2]int {
	if n <= single {
		return [][2]int{{0, n}}
	}
	var out [][2]int
	for start := 0; start < n; {
		end := min(start+multi, n)
		if end < n && keep(end) {
			end--
		}
		out = append(out, [2]int{start, end})
		start = end
	}
	return out
}

// encodeAddress makes the destination address of an SMS-SUBMIT.
func encodeAddress(to string) ([]byte, error) {
	num, intl := strings.CutPrefix(to, "+")
	if num == "" || len(num) > 20 || strings.Trim(num, "0123456789*#") != "" {
		return nil, fmt.Errorf("pdu: %q is not a phone number", to)
	}
	toa := byte(0x81) // unknown type, ISDN numbering plan
	if intl {
		toa = 0x91
	}
	out := []byte{byte(len(num)), toa}
	for i := 0; i < len(num); i += 2 {
		lo := digit(num[i])
		hi := byte(0xf)
		if i+1 < len(num) {
			hi = digit(num[i+1])
		}
		out = append(out, hi<<4|lo)
	}
	return out, nil
}

// digit returns the semi-octet of a digit, "*" or "#".
func digit(c byte) byte {
	switch c {
	case '*':
		return 0xa
	case '#':
		return 0xb
	}
	return c - '0'
}

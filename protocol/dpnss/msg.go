package dpnss

import (
	"errors"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Type is the first octet of a layer 3 message: the message group in
// bits 8 to 5 and the message type in bits 4 to 1 (ND1301 section 4,
// annex 5).
type Type uint8

// The messages.
const (
	ISRMC Type = 0x00 // initial service request, complete
	ISRMI Type = 0x01 // initial service request, incomplete
	RMC   Type = 0x02 // recall, complete
	RMI   Type = 0x03 // recall, incomplete
	CCM   Type = 0x05 // call connected
	NIM   Type = 0x06 // network indication
	CRM   Type = 0x08 // clear request; also the clear indication (CIM)
	NAM   Type = 0x09 // number acknowledge
	RRM   Type = 0x0a // recall rejection
	SSRMI Type = 0x0b // subsequent service request, incomplete
	SSRMC Type = 0x0c // subsequent service request, complete
	EEMC  Type = 0x22 // end-to-end message, complete
	EEMI  Type = 0x23 // end-to-end message, incomplete
	SCRM  Type = 0x24 // single-channel clear request
	SCIM  Type = 0x25 // single-channel clear indication
	ERMC  Type = 0x26 // end-to-end recall, complete
	ERMI  Type = 0x27 // end-to-end recall, incomplete
	NSIM  Type = 0x28 // non specified information
	LLMC  Type = 0x40 // link-by-link message, complete
	LLMI  Type = 0x41 // link-by-link message, incomplete
	LLRM  Type = 0x42 // link-by-link reject
	SM    Type = 0x44 // swap
	LMM   Type = 0x45 // link maintenance
	LMRM  Type = 0x46 // link maintenance reject
)

// CIM is the clear indication: the same code as CRM. The direction
// tells them apart: a CIM answers a CRM.
const CIM = CRM

// hasSIC tells whether a message has a service indicator code after the
// first octet.
func (t Type) hasSIC() bool {
	switch t {
	case ISRMC, ISRMI, RMC, RMI, ERMC, ERMI:
		return true
	}
	return false
}

// hasCause tells whether a message has a clearing or rejection cause
// after the first octet.
func (t Type) hasCause() bool {
	switch t {
	case CRM, RRM, SCRM, SCIM, LLRM, LMRM:
		return true
	}
	return false
}

// The service indicator codes of telephony (ND1301 section 4, annex 1,
// table 1).
const (
	SICSpeechALaw = 0x10 // 64 kbit/s G.711 A-law or analogue
	SICSpeechULaw = 0x12 // 64 kbit/s G.711 µ-law or analogue
)

// Msg is a layer 3 message.
type Msg struct {
	Type  Type
	SIC   []byte // the service indicator code of ISRM, RM and ERM
	Cause Cause  // the clearing cause of CRM, CIM, RRM, SCRM, SCIM and LLRM
	// Field is the selection or indication field: Supplementary
	// Information Strings and, in a selection field, the destination
	// digits at the end.
	Field string
}

// ErrSyntax tells that a message is not valid.
var ErrSyntax = errors.New("dpnss: message syntax")

// ParseMsg decodes a layer 3 message.
func ParseMsg(b []byte) (Msg, error) {
	if len(b) == 0 {
		return Msg{}, ErrSyntax
	}
	m := Msg{Type: Type(b[0])}
	b = b[1:]
	switch {
	case m.Type.hasSIC():
		// The extension bit (bit 8) is 1 when another octet follows.
		n := 0
		for n < len(b) && b[n]&0x80 != 0 {
			n++
		}
		if n == len(b) {
			return Msg{}, ErrSyntax
		}
		m.SIC, b = append([]byte(nil), b[:n+1]...), b[n+1:]
	case m.Type.hasCause():
		if len(b) == 0 {
			return Msg{}, ErrSyntax
		}
		m.Cause, b = Cause(b[0]), b[1:]
	}
	// Bit 8 of an IA5 character is not used (annex 4).
	f := make([]byte, len(b))
	for i, c := range b {
		f[i] = c & 0x7f
	}
	m.Field = string(f)
	return m, nil
}

// Append encodes the message.
func (m Msg) Append(b []byte) []byte {
	b = append(b, byte(m.Type))
	switch {
	case m.Type.hasSIC():
		b = append(b, m.SIC...)
	case m.Type.hasCause():
		b = append(b, byte(m.Cause))
	}
	return append(b, m.Field...)
}

// String is a Supplementary Information String: "*ID*param*param#"
// (ND1301 section 4, 3.1).
type String struct {
	ID     string // digits and an optional capital letter, for example "39F"
	Params []string
}

// The identifiers of the strings that D-PBX uses (ND1301 section 4,
// annex 2).
const (
	IDCLCOrd = "1"   // calling or called line category: ordinary
	IDCLI    = "50"  // originating or called line identity
	IDText   = "100" // textual display: (1) text (2) text type
	IDDVGI   = "37F" // diverting immediate: the B party
	IDDVGB   = "38F" // diverting on busy
	IDDVGR   = "39F" // diverting on no reply
	IDDVTI   = "40B" // divert immediate: the C party
	IDDVTB   = "41B" // divert on busy
	IDDVTR   = "45"  // divert on no reply
	IDSNU    = "94"  // signal not understood: the identifier
)

// TextName is the text type of a name in the TEXT string.
const TextName = "1"

// maxText is the longest parameter of the TEXT string.
const maxText = 24

// Append encodes the string.
func (s String) Append(b []byte) []byte {
	b = append(b, '*')
	b = append(b, s.ID...)
	for _, p := range s.Params {
		b = append(b, '*')
		b = append(b, p...)
	}
	return append(b, '#')
}

// Param returns parameter i, or "".
func (s String) Param(i int) string {
	if i < len(s.Params) {
		return s.Params[i]
	}
	return ""
}

// Number returns the numeric part of the identifier.
func (s String) Number() string { return strings.TrimRight(s.ID, upper) }

// upper are the suffix letters of the identifiers.
const upper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// MandatoryAtEnd tells whether an end PBX that does not know the string
// must reject the message (ND1301 section 4, table 1): the suffixes B,
// E, H, K, N, Q, T, W and Z.
func (s String) MandatoryAtEnd() bool {
	suf := strings.TrimPrefix(s.ID, s.Number())
	return len(suf) == 1 && strings.Contains("BEHKNQTWZ", suf)
}

// ParseField splits a selection or indication field into its strings
// and the destination digits after them.
func ParseField(f string) (strs []String, digits string, err error) {
	for strings.HasPrefix(f, "*") {
		end := strings.IndexByte(f, '#')
		if end < 0 {
			return nil, "", ErrSyntax
		}
		parts := strings.Split(f[1:end], "*")
		if !validID(parts[0]) {
			return nil, "", ErrSyntax
		}
		strs = append(strs, String{ID: parts[0], Params: parts[1:]})
		f = f[end+1:]
	}
	if strings.Trim(f, "0123456789") != "" {
		return nil, "", ErrSyntax
	}
	return strs, f, nil
}

// validID tells whether an identifier is digits and an optional
// capital letter.
func validID(id string) bool {
	num := strings.TrimRight(id, upper)
	return num != "" && len(id)-len(num) <= 1 && strings.Trim(num, "0123456789") == ""
}

// Find returns the first string with one of the identifiers.
func Find(strs []String, ids ...string) (String, bool) {
	for _, s := range strs {
		for _, id := range ids {
			if s.ID == id {
				return s, true
			}
		}
	}
	return String{}, false
}

// EncodeText makes the parameter of a TEXT string: 24 IA5 characters
// or fewer, with "*" as TC1 and "#" as TC2 (annex 2). A letter with an
// accent loses the accent; other characters become "?".
func EncodeText(s string) string {
	out := make([]byte, 0, maxText)
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue // the accent of the letter before
		}
		if len(out) == maxText {
			break
		}
		switch {
		case r == '*':
			out = append(out, 0x01)
		case r == '#':
			out = append(out, 0x02)
		case r == '£':
			out = append(out, 0x24) // the UK version of IA5
		case r >= 0x20 && r < 0x7f && r != '$':
			out = append(out, byte(r))
		default:
			out = append(out, '?')
		}
	}
	return string(out)
}

// DecodeText reads the parameter of a TEXT string.
func DecodeText(p string) string {
	var b strings.Builder
	for _, c := range []byte(p) {
		switch {
		case c == 0x01:
			b.WriteByte('*')
		case c == 0x02:
			b.WriteByte('#')
		case c == 0x24:
			b.WriteString("£")
		case c >= 0x20 && c < 0x7f:
			b.WriteByte(c)
		}
	}
	return b.String()
}

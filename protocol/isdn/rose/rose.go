// Package rose encodes the remote operations of ISDN supplementary
// services (ROSE, ITU-T X.880 and Q.932) in the facility information
// element. It has the operations of call completion on a point to point
// line: CCBS-T and CCNR-T (ETSI EN 300 359 and EN 301 065), and the
// QSIG operations of private networks (qsig.go).
package rose

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The kinds of components (the context tags of X.880).
const (
	Invoke byte = 0xa1
	Result byte = 0xa2
	Error  byte = 0xa3
	Reject byte = 0xa4
)

// The protocol profiles: the first octet of the facility element
// (Q.932 4.5.3.2). QSIG uses the networking extensions: a header comes
// before the components (ECMA-165 11.3).
const (
	profile     = 0x91 // remote operations protocol
	profileQSIG = 0x9f // networking extensions
)

// The BER tags that the package uses.
const (
	tagBoolean  = 0x01
	tagInteger  = 0x02
	tagOID      = 0x06
	tagEnum     = 0x0a
	tagSequence = 0x30
)

// ErrSyntax is a facility element that the package cannot read.
var ErrSyntax = errors.New("rose: bad syntax")

// Code is an operation or an error code: a local integer or a global
// object identifier. Codes are comparable.
type Code struct {
	Local  int
	Global string // the content octets of the object identifier; "" for a local code
}

// global returns the code with the object identifier base.n.
func global(base []uint32, n uint32) Code {
	return Code{Global: string(appendOID(nil, append(append([]uint32(nil), base...), n)))}
}

// String returns the code, for the logs.
func (c Code) String() string {
	if c.Global == "" {
		return strconv.Itoa(c.Local)
	}
	arcs, err := parseOID([]byte(c.Global))
	if err != nil {
		return "bad OID"
	}
	s := make([]string, len(arcs))
	for i, a := range arcs {
		s[i] = strconv.FormatUint(uint64(a), 10)
	}
	return strings.Join(s, ".")
}

// The object identifiers of the operations and errors of CCBS-T and
// CCNR-T: {itu-t(0) identified-organization(4) etsi(0) 359 or 1065
// private-networks-operations-and-errors(2)}.
var (
	ccbsT = []uint32{0, 4, 0, 359, 2}
	ccnrT = []uint32{0, 4, 0, 1065, 2}
)

// The operations of call completion on a point to point line.
var (
	CCBSTRequest        = global(ccbsT, 1) // the user asks for CCBS
	CCBSTCall           = global(ccbsT, 2) // the SETUP of the recall
	CCBSTSuspend        = global(ccbsT, 3) // the user is busy
	CCBSTResume         = global(ccbsT, 4) // the user is free again
	CCBSTRemoteUserFree = global(ccbsT, 5) // the called user is free
	CCBSTAvailable      = global(ccbsT, 6) // the network offers CCBS
	CCNRTRequest        = global(ccnrT, 1) // the user asks for CCNR
)

// The errors of a call completion request.
var (
	LongTermDenial  = global(ccbsT, 20)
	ShortTermDenial = global(ccbsT, 21)
	NotSubscribed   = Code{Local: 0}
)

// Component is one ROSE component of a facility element.
type Component struct {
	Kind     byte // Invoke, Result, Error or Reject
	InvokeID int
	Code     Code   // the operation of Invoke and Result, the error of Error
	Arg      []byte // the encoded argument, result or parameter; nil for none
}

// Facility returns the content of a facility element with the
// components.
func Facility(cs ...Component) []byte { return appendComponents([]byte{profile}, cs) }

// appendComponents encodes the components after a header.
func appendComponents(b []byte, cs []Component) []byte {
	for _, c := range cs {
		b = c.append(b)
	}
	return b
}

// append encodes the component.
func (c Component) append(b []byte) []byte {
	v := appendTLV(nil, tagInteger, appendInt(nil, c.InvokeID))
	switch c.Kind {
	case Result:
		if c.Code != (Code{}) || c.Arg != nil {
			r := c.Code.append(nil)
			r = append(r, c.Arg...)
			v = appendTLV(v, tagSequence, r)
		}
	case Reject:
		v = append(v, c.Arg...)
	default:
		v = c.Code.append(v)
		v = append(v, c.Arg...)
	}
	return appendTLV(b, c.Kind, v)
}

// append encodes the code.
func (c Code) append(b []byte) []byte {
	if c.Global != "" {
		return appendTLV(b, tagOID, []byte(c.Global))
	}
	return appendTLV(b, tagInteger, appendInt(nil, c.Local))
}

// ParseFacility reads the components of a facility element, with the
// remote operations profile or the QSIG profile. It skips the QSIG
// header. It returns ErrSyntax for another protocol profile.
func ParseFacility(b []byte) ([]Component, error) {
	if len(b) == 0 || (b[0]&0x1f != profile&0x1f && b[0]&0x1f != profileQSIG&0x1f) {
		return nil, ErrSyntax
	}
	b = b[1:]
	var cs []Component
	for len(b) > 0 {
		tag, v, rest, err := readTLV(b)
		if err != nil {
			return nil, err
		}
		b = rest
		if tag < Invoke || tag > Reject {
			continue // the QSIG header: the network facility extension and the interpretation
		}
		c, err := parseComponent(tag, v)
		if err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	return cs, nil
}

// parseComponent reads the content of one component.
func parseComponent(kind byte, v []byte) (Component, error) {
	c := Component{Kind: kind}
	tag, id, rest, err := readTLV(v)
	if err != nil || tag != tagInteger {
		return c, ErrSyntax
	}
	c.InvokeID = parseInt(id)
	switch kind {
	case Result:
		if len(rest) == 0 {
			return c, nil
		}
		tag, seq, _, err := readTLV(rest)
		if err != nil || tag != tagSequence {
			return c, ErrSyntax
		}
		rest = seq
	case Reject:
		c.Arg = rest
		return c, nil
	case Invoke:
		// A linked ID [0] can come before the operation.
		if len(rest) > 0 && rest[0] == 0x80 {
			_, _, rest, err = readTLV(rest)
			if err != nil {
				return c, err
			}
		}
	}
	tag, code, arg, err := readTLV(rest)
	switch {
	case err != nil:
		return c, err
	case tag == tagOID:
		c.Code = Code{Global: string(code)}
	case tag == tagInteger:
		c.Code = Code{Local: parseInt(code)}
	default:
		return c, ErrSyntax
	}
	if len(arg) > 0 {
		c.Arg = arg
	}
	return c, nil
}

// Find returns the first component of a kind and a code in a facility
// element.
//
//   - fac: the content of the facility element; nil gives false.
func Find(fac []byte, kind byte, code Code) (Component, bool) {
	cs, err := ParseFacility(fac)
	if err != nil {
		return Component{}, false
	}
	for _, c := range cs {
		if c.Kind == kind && (kind == Reject || c.Code == code) {
			return c, true
		}
	}
	return Component{}, false
}

// FindID returns the Result, Error or Reject component of an invoke ID.
func FindID(fac []byte, id int) (Component, bool) {
	cs, err := ParseFacility(fac)
	if err != nil {
		return Component{}, false
	}
	for _, c := range cs {
		if c.Kind != Invoke && c.InvokeID == id {
			return c, true
		}
	}
	return Component{}, false
}

// appendTLV appends a tag, a definite length and the value.
func appendTLV(b []byte, tag byte, v []byte) []byte {
	b = append(b, tag)
	switch n := len(v); {
	case n < 0x80:
		b = append(b, byte(n))
	case n < 0x100:
		b = append(b, 0x81, byte(n))
	default:
		b = append(b, 0x82, byte(n>>8), byte(n))
	}
	return append(b, v...)
}

// readTLV reads one element with a one-octet tag and a definite
// length.
func readTLV(b []byte) (tag byte, v, rest []byte, err error) {
	if len(b) < 2 || b[0]&0x1f == 0x1f {
		return 0, nil, nil, ErrSyntax
	}
	tag, n, i := b[0], int(b[1]), 2
	if n&0x80 != 0 {
		k := n & 0x7f
		if k == 0 || k > 2 || len(b) < 2+k {
			return 0, nil, nil, ErrSyntax // indefinite or too long
		}
		n = 0
		for _, c := range b[2 : 2+k] {
			n = n<<8 | int(c)
		}
		i += k
	}
	if len(b) < i+n {
		return 0, nil, nil, ErrSyntax
	}
	return tag, b[i : i+n], b[i+n:], nil
}

// appendInt appends the content octets of an INTEGER.
func appendInt(b []byte, n int) []byte {
	var v []byte
	for {
		v = append([]byte{byte(n)}, v...)
		n >>= 8
		if (n == 0 && v[0]&0x80 == 0) || (n == -1 && v[0]&0x80 != 0) {
			return append(b, v...)
		}
	}
}

// parseInt reads the content octets of an INTEGER of at most 4 octets.
func parseInt(v []byte) int {
	if len(v) == 0 || len(v) > 4 {
		return 0
	}
	n := int(int8(v[0]))
	for _, c := range v[1:] {
		n = n<<8 | int(c)
	}
	return n
}

// appendOID appends the content octets of an object identifier.
func appendOID(b []byte, arcs []uint32) []byte {
	first := append([]uint32{arcs[0]*40 + arcs[1]}, arcs[2:]...)
	for _, a := range first {
		var v []byte
		for {
			v = append([]byte{byte(a & 0x7f)}, v...)
			if a >>= 7; a == 0 {
				break
			}
		}
		for i := range len(v) - 1 {
			v[i] |= 0x80
		}
		b = append(b, v...)
	}
	return b
}

// parseOID reads the content octets of an object identifier.
func parseOID(v []byte) ([]uint32, error) {
	var arcs []uint32
	var a uint32
	for i, c := range v {
		a = a<<7 | uint32(c&0x7f)
		if c&0x80 != 0 {
			if i == len(v)-1 {
				return nil, ErrSyntax
			}
			continue
		}
		if len(arcs) == 0 {
			x := min(a/40, 2)
			arcs = append(arcs, x, a-40*x)
		} else {
			arcs = append(arcs, a)
		}
		a = 0
	}
	if len(arcs) == 0 {
		return nil, ErrSyntax
	}
	return arcs, nil
}

// errorf returns ErrSyntax with a reason.
func errorf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrSyntax}, args...)...)
}

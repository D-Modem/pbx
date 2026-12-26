package rose

import "strings"

// CCRequest is the argument of CCBS-T-Request and CCNR-T-Request.
type CCRequest struct {
	Destination string // the called number; "+" for an international number
	Bearer      []byte // the bearer capability element of the first call, with its identifier and length
	Retention   bool   // the request goes on if the called user is busy again
	Originating string // the calling number, or ""
}

// Append encodes the argument.
func (r CCRequest) Append(b []byte) []byte {
	v := appendAddress(nil, r.Destination)
	v = appendTLV(v, 0x40, r.Bearer) // [APPLICATION 0] Q931InformationElement
	if r.Retention {
		v = appendTLV(v, 0x81, []byte{0xff})
	}
	if r.Originating != "" {
		v = appendAddress(v, r.Originating)
	}
	return appendTLV(b, tagSequence, v)
}

// ParseCCRequest reads the argument of a request.
func ParseCCRequest(arg []byte) (CCRequest, error) {
	var r CCRequest
	tag, v, _, err := readTLV(arg)
	if err != nil || tag != tagSequence {
		return r, ErrSyntax
	}
	if r.Destination, v, err = parseAddress(v); err != nil {
		return r, err
	}
	for len(v) > 0 {
		var (
			t byte
			x []byte
		)
		if v[0] == tagSequence {
			r.Originating, v, err = parseAddress(v)
			if err != nil {
				return r, err
			}
			continue
		}
		if t, x, v, err = readTLV(v); err != nil {
			return r, err
		}
		switch t {
		case 0x40:
			r.Bearer = x
		case 0x81:
			r.Retention = len(x) == 1 && x[0] != 0
		}
	}
	return r, nil
}

// RetentionResult encodes the result of a request: retentionSupported.
func RetentionResult(retain bool) []byte {
	v := byte(0)
	if retain {
		v = 0xff
	}
	return appendTLV(nil, tagBoolean, []byte{v})
}

// appendAddress encodes an Address: a SEQUENCE with a PartyNumber. An
// international number is a publicPartyNumber [1]; another number is an
// unknownPartyNumber [0].
func appendAddress(b []byte, number string) []byte {
	var pn []byte
	if d, ok := strings.CutPrefix(number, "+"); ok {
		pub := appendTLV(nil, tagEnum, []byte{1}) // international number
		pub = appendTLV(pub, 0x12, []byte(d))     // NumericString
		pn = appendTLV(nil, 0xa1, pub)
	} else {
		pn = appendTLV(nil, 0x80, []byte(number))
	}
	return appendTLV(b, tagSequence, pn)
}

// parseAddress reads an Address and returns the number and the rest.
func parseAddress(b []byte) (string, []byte, error) {
	tag, v, rest, err := readTLV(b)
	if err != nil || tag != tagSequence {
		return "", nil, ErrSyntax
	}
	tag, pn, _, err := readTLV(v)
	if err != nil {
		return "", nil, err
	}
	switch tag {
	case 0x80, 0x83, 0x84, 0x85, 0x88: // unknown, data, telex, private (implicit digits) and national standard
		return string(pn), rest, nil
	case 0xa1: // publicPartyNumber
		t, ton, x, err := readTLV(pn)
		if err != nil || t != tagEnum || len(ton) != 1 {
			return "", nil, ErrSyntax
		}
		_, digits, _, err := readTLV(x)
		if err != nil {
			return "", nil, err
		}
		if ton[0] == 1 {
			return "+" + string(digits), rest, nil
		}
		return string(digits), rest, nil
	}
	return "", nil, errorf("party number tag 0x%02x", tag)
}

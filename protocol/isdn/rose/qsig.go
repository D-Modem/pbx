package rose

// The QSIG operations have local codes (ECMA-164, ECMA-242).
var (
	CallingName   = Code{Local: 0} // the name of the caller, in SETUP
	CalledName    = Code{Local: 1} // the name of the called user, in ALERTING
	ConnectedName = Code{Local: 2} // the name of the user that answers, in CONNECT
	BusyName      = Code{Local: 3} // the name of a busy user, in DISCONNECT
	MWIActivate   = Code{Local: 80}
	MWIDeactivate = Code{Local: 81}
)

// maxName is the longest name of ECMA-164 (NameData), in octets.
const maxName = 50

// QSIGFacility returns the content of a facility element of a QSIG line
// with the components. The header tells that the end PINXs are the
// source and the destination, and that the far end discards an invoke
// that it does not know (ECMA-165 11.3).
func QSIGFacility(cs ...Component) []byte {
	b := []byte{profileQSIG}
	nfe := appendTLV(nil, 0x80, []byte{0}) // sourceEntity: endPINX
	nfe = appendTLV(nfe, 0x82, []byte{0})  // destinationEntity: endPINX
	b = appendTLV(b, 0xaa, nfe)            // [10] NetworkFacilityExtension
	b = appendTLV(b, 0x8b, []byte{0})      // [11] interpretation: discardAnyUnrecognisedInvokePdu
	return appendComponents(b, cs)
}

// Name is the argument of the name operations (ECMA-164).
type Name struct {
	Text       string // UTF-8; at most 50 characters are sent
	Restricted bool   // the name is not for presentation
}

// Append encodes the name. A name with no text is "name not
// available", or "presentation restricted" if Restricted.
func (n Name) Append(b []byte) []byte {
	if n.Text == "" {
		if n.Restricted {
			return appendTLV(b, 0x87, nil) // [7] namePresentationRestrictedNull
		}
		return appendTLV(b, 0x84, nil) // [4] nameNotAvailable
	}
	tag := byte(0x80) // [0] namePresentationAllowedSimple
	if n.Restricted {
		tag = 0x82 // [2] namePresentationRestrictedSimple
	}
	return appendTLV(b, tag, latin1(n.Text))
}

// ParseName reads a name argument. A name of another character set
// than ISO 8859-1 is read as ISO 8859-1.
func ParseName(arg []byte) (Name, error) {
	tag, v, _, err := readTLV(arg)
	if err != nil {
		return Name{}, err
	}
	switch tag {
	case 0x80, 0x82: // simple
		return Name{Text: fromLatin1(v), Restricted: tag == 0x82}, nil
	case 0xa1, 0xa3: // extended: the name, then the character set
		t, data, _, err := readTLV(v)
		if err != nil || t != 0x04 {
			return Name{}, ErrSyntax
		}
		return Name{Text: fromLatin1(data), Restricted: tag == 0xa3}, nil
	case 0x84:
		return Name{}, nil
	case 0x87:
		return Name{Restricted: true}, nil
	}
	return Name{}, errorf("name tag 0x%02x", tag)
}

// MWI is the argument of MWIActivate and MWIDeactivate (ECMA-242): the
// message waiting lamp of a user of the far PINX.
type MWI struct {
	User  string // the number of the user, the served user
	Count int    // the number of messages; -1 for none (always none in MWIDeactivate)
}

// basicSpeech is the basic service of a voicemail message: speech.
const basicSpeech = 1

// Append encodes the argument. Give Count -1 to MWIDeactivate.
func (m MWI) Append(b []byte) []byte {
	v := appendPartyNumber(nil, m.User)
	v = appendTLV(v, tagEnum, []byte{basicSpeech})
	if m.Count >= 0 {
		v = appendTLV(v, 0x83, appendInt(nil, min(m.Count, 65535))) // [3] nbOfMessages
	}
	return appendTLV(b, tagSequence, v)
}

// ParseMWI reads the argument of MWIActivate or MWIDeactivate.
func ParseMWI(arg []byte) (MWI, error) {
	m := MWI{Count: -1}
	tag, v, _, err := readTLV(arg)
	if err != nil || tag != tagSequence {
		return m, ErrSyntax
	}
	if m.User, v, err = parsePartyNumber(v); err != nil {
		return m, err
	}
	for len(v) > 0 {
		var (
			t byte
			x []byte
		)
		if t, x, v, err = readTLV(v); err != nil {
			return m, err
		}
		if t == 0x83 {
			m.Count = parseInt(x)
		}
	}
	return m, nil
}

// latin1 returns the text in ISO 8859-1, at most maxName octets. A
// character that ISO 8859-1 does not have becomes "?".
func latin1(s string) []byte {
	b := make([]byte, 0, min(len(s), maxName))
	for _, r := range s {
		if len(b) == maxName {
			break
		}
		if r > 0xff {
			r = '?'
		}
		b = append(b, byte(r))
	}
	return b
}

// fromLatin1 returns ISO 8859-1 text as UTF-8.
func fromLatin1(b []byte) string {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

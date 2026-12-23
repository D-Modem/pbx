package pdu

import (
	"encoding/hex"
	"strings"
)

// USSDText returns the text of a +CUSD response.
//
//   - s: the string of the response.
//   - dcs: its data coding scheme.
//   - packed: the modem gives GSM 7-bit text as packed octets in hex
//     (Huawei modems do).
func USSDText(s string, dcs int, packed bool) string {
	b, err := hex.DecodeString(s)
	if err != nil || len(s) == 0 {
		return s // plain text in the character set of AT+CSCS
	}
	switch {
	case Alphabet(dcs) == UCS2 && len(b)%2 == 0:
		return fromUCS2(b)
	case packed && Alphabet(dcs) == GSM7:
		t := text(unpack(b, len(b)*8/7, 0))
		// 8 septets fill 7 octets: a last CR is padding (23.038 6.1.2.3.1).
		return strings.TrimSuffix(t, "\r")
	}
	return s
}

// USSDRequest returns the string of a USSD request for AT+CUSD.
//
//   - code: the request, for example "*100#".
//   - packed: the modem wants packed GSM 7-bit octets in hex.
func USSDRequest(code string, packed bool) string {
	if !packed {
		return code
	}
	sep := septets(code)
	if len(sep)%8 == 7 {
		sep = append(sep, '\r') // so that the last septet is not read as "@"
	}
	return strings.ToUpper(hex.EncodeToString(pack(sep, 0)))
}

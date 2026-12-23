package sip

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/emiago/sipgo/sip"
)

// attestation returns the STIR/SHAKEN result of a call from a trunk
// (guard.Caller.Attest).
//
// The carrier verifies the signature and puts the result in the
// "verstat" parameter of P-Asserted-Identity or From (ATIS-1000074):
// TN-Validation-Passed (with -A, -B or -C at some carriers),
// TN-Validation-Failed or No-TN-Validation. With no verstat, the
// "attest" claim of the Identity header (RFC 8224, RFC 8588) gives the
// level. D-PBX does not check the signature of the Identity header
// itself: only a trusted trunk sets Attest.
func attestation(req *sip.Request) string {
	for _, name := range []string{"P-Asserted-Identity", "From"} {
		h := req.GetHeader(name)
		if h == nil {
			continue
		}
		if v := verstat(h.Value()); v != "" {
			return v
		}
	}
	if h := req.GetHeader("Identity"); h != nil {
		if a := identityAttest(h.Value()); a != "" {
			return a
		}
	}
	return ""
}

// verstat reads the verstat parameter of a header value.
func verstat(v string) string {
	i := strings.Index(strings.ToLower(v), "verstat=")
	if i < 0 {
		return ""
	}
	val := v[i+len("verstat="):]
	if end := strings.IndexAny(val, ";>,@ "); end >= 0 {
		val = val[:end]
	}
	switch val = strings.ToLower(val); {
	case val == "tn-validation-passed", val == "tn-validation-passed-a":
		return "A"
	case val == "tn-validation-passed-b":
		return "B"
	case val == "tn-validation-passed-c":
		return "C"
	case val == "tn-validation-failed" || strings.HasPrefix(val, "tn-validation-failed-"):
		return "failed"
	case val == "no-tn-validation":
		return "none"
	}
	return ""
}

// identityAttest reads the attest claim of the PASSporT in an Identity
// header: the payload is the second part of the JWT before ";".
func identityAttest(v string) string {
	jwt, _, _ := strings.Cut(strings.TrimSpace(v), ";")
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Attest string `json:"attest"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	switch a := strings.ToUpper(claims.Attest); a {
	case "A", "B", "C":
		return a
	}
	return ""
}

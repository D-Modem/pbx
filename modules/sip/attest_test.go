package sip

import (
	"encoding/base64"
	"testing"

	"github.com/emiago/sipgo/sip"
)

// TestAttestation reads verstat and the Identity header.
func TestAttestation(t *testing.T) {
	passport := "eyJhbGciOiJFUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(`{"attest":"B","orig":{"tn":"15551234567"}}`)) + ".c2ln;info=<https://cert.example/c.pem>"
	for _, c := range []struct {
		headers map[string]string
		want    string
	}{
		{map[string]string{"P-Asserted-Identity": "<sip:+15551234567;verstat=TN-Validation-Passed@telnyx.com;user=phone>"}, "A"},
		{map[string]string{"P-Asserted-Identity": "<tel:+15551234567;verstat=TN-Validation-Passed-C>"}, "C"},
		{map[string]string{"P-Asserted-Identity": "<tel:+15551234567;verstat=TN-Validation-Failed>"}, "failed"},
		{map[string]string{"P-Asserted-Identity": "<tel:+15551234567;verstat=No-TN-Validation>"}, "none"},
		{map[string]string{"Identity": passport}, "B"},
		{map[string]string{"Identity": "garbage"}, ""},
		{nil, ""},
	} {
		req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "200", Host: "pbx"})
		for k, v := range c.headers {
			req.AppendHeader(sip.NewHeader(k, v))
		}
		if got := attestation(req); got != c.want {
			t.Errorf("%v: %q, want %q", c.headers, got, c.want)
		}
	}
}

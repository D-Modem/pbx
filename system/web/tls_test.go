package web

import (
	"crypto/tls"
	"testing"
)

func TestTLSConfig(t *testing.T) {
	if tc, err := tlsConfig(Config{}); tc != nil || err != nil {
		t.Errorf("no TLS: %v %v", tc, err)
	}
	get := func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &tls.Certificate{}, nil }
	if tc, err := tlsConfig(Config{ACME: true, GetCertificate: get}); err != nil || tc.GetCertificate == nil {
		t.Errorf("acme: %v %v", tc, err)
	}
	for _, bad := range []Config{
		{ACME: true},
		{ACME: true, TLSCert: "c.pem", GetCertificate: get},
		{TLSCert: "missing.pem", TLSKey: "missing.key"},
	} {
		if _, err := tlsConfig(bad); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

package sip

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// TestCloudPreset makes a Microsoft Teams trunk from its preset. The
// preset needs contact_host, and gives the failover hosts, the
// signaling ranges, the headers and the keepalive.
func TestCloudPreset(t *testing.T) {
	dns := fakeDNS{}
	if _, err := newTrunk("teams", TrunkConfig{Provider: "teams"}, dns); err == nil {
		t.Error("teams with no contact_host: no error")
	}
	tr, err := newTrunk("teams", TrunkConfig{Provider: "teams", ContactHost: "sbc.example.com",
		Headers: map[string]string{"X-Test": "1"}}, dns)
	if err != nil {
		t.Fatal(err)
	}
	c := tr.cfg
	if c.Transport != "tls" || c.SRTP != "required" || c.Keepalive != 60 || c.FromDomain != "sbc.example.com" {
		t.Errorf("teams: %+v", c)
	}
	if len(c.Fallback) != 2 || len(c.Match) != 2 {
		t.Errorf("fallback %v match %v, want 2 of each", c.Fallback, c.Match)
	}
	if c.Headers["X-MS-SBC"] == "" || c.Headers["X-Test"] != "1" {
		t.Errorf("headers %v, want the preset and the trunk headers", c.Headers)
	}
	// A trunk with its own host does not take the failover hosts.
	tr, err = newTrunk("teams", TrunkConfig{Provider: "teams", ContactHost: "sbc.example.com", Host: "sip-du-a-eu.pstnhub.microsoft.com:5061"}, dns)
	if err != nil || len(tr.cfg.Fallback) != 0 {
		t.Errorf("own host: %v, fallback %v", err, tr.cfg.Fallback)
	}
}

// TestHopsFallback looks up the fallback hosts after the host. The
// servers of a fallback host keep its name for the TLS check.
func TestHopsFallback(t *testing.T) {
	dns := fakeDNS{a: map[string][]netip.Addr{
		"a.example": {netip.MustParseAddr("192.0.2.1")},
		"b.example": {netip.MustParseAddr("192.0.2.2")},
	}}
	tr, err := newTrunk("t", TrunkConfig{Host: "a.example:5061", Transport: "tls", Fallback: []string{"b.example:5061", "none.example"}}, dns)
	if err != nil {
		t.Fatal(err)
	}
	a, b := netip.MustParseAddrPort("192.0.2.1:5061"), netip.MustParseAddrPort("192.0.2.2:5061")
	if got := addrsOf(tr.hops.servers); !slices.Equal(got, []netip.AddrPort{a, b}) {
		t.Fatalf("servers %v, want %v %v", got, a, b)
	}
	if tr.hops.nameOf(a) != "a.example" || tr.hops.nameOf(b) != "b.example" {
		t.Errorf("names %s %s", tr.hops.nameOf(a), tr.hops.nameOf(b))
	}
	if !tr.hops.failed(a) || tr.hops.current() != b {
		t.Errorf("after a failure: current %v, want %v", tr.hops.current(), b)
	}
	// The host does not resolve: the fallback host still works.
	tr, err = newTrunk("t", TrunkConfig{Host: "down.example:5061", Transport: "tls", Fallback: []string{"b.example:5061"}}, dns)
	if err != nil || tr.hops.current() != b {
		t.Errorf("host down: %v, current %v", err, tr.hops.current())
	}
}

// optionsServer starts a TCP SIP server that answers OPTIONS with 200
// and sends each OPTIONS to the channel. It returns the port.
func optionsServer(t *testing.T, got chan<- *sip.Request) int {
	t.Helper()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("test-cloud"))
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := sipgo.NewServer(ua)
	srv.OnOptions(func(req *sip.Request, tx sip.ServerTransaction) {
		select {
		case got <- req:
		default:
		}
		tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.ServeTCP(l)
	t.Cleanup(func() { ua.Close(); l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

// TestTrunkKeepalive sends OPTIONS with the Contact host and the
// headers of the trunk, and shows the trunk as up.
func TestTrunkKeepalive(t *testing.T) {
	got := make(chan *sip.Request, 4)
	port := optionsServer(t, got)
	ch := startPBX(t, Config{Trunks: map[string]TrunkConfig{"cloud": {
		Host: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port)).String(), Transport: "tcp",
		ContactHost: "sbc.example.com", Keepalive: 1, Headers: map[string]string{"X-MS-SBC": "D-Modem/D-PBX"},
	}}})

	var req *sip.Request
	select {
	case req = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("no keepalive OPTIONS")
	}
	if c := req.Contact(); c == nil || c.Address.Host != "sbc.example.com" {
		t.Errorf("Contact %v, want the host sbc.example.com", c)
	}
	if h := req.GetHeader("X-MS-SBC"); h == nil || h.Value() != "D-Modem/D-PBX" {
		t.Errorf("X-MS-SBC %v", h)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := ch.TrunkStatus()
		if len(st) == 1 && st[0].Keepalive && st[0].Up {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status %+v, want up", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestTLSSocket opens the SIP over TLS socket. A TLS client gets an
// answer to OPTIONS, and a TLS trunk gives the port of the socket in
// its Contact.
func TestTLSSocket(t *testing.T) {
	cert, _ := selfSigned(t)
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	der, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0o600)
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)

	ch := startPBX(t, Config{
		TLS:    &TLSConfig{Port: freeTCPPort(t), TLSCert: certFile, TLSKey: keyFile},
		Trunks: map[string]TrunkConfig{"cloud": {Host: "192.0.2.9:5061", Transport: "tls", ContactHost: "sbc.example.com"}},
	})
	ep := ch.eps[0]
	if ep.tlsPort == 0 {
		t.Fatal("no TLS socket")
	}
	tr, _ := ch.trunk("cloud")
	c := tr.contact(ep, "dpbx")
	if tp, _ := c.UriParams.Get("transport"); c.Port != ep.tlsPort || c.Host != "sbc.example.com" || tp != "tls" {
		t.Errorf("Contact %s, want sbc.example.com at the TLS port %d", c.String(), ep.tlsPort)
	}

	pool := x509.NewCertPool()
	pool.AddCert(mustParse(t, cert.Certificate[0]))
	ua, err := sipgo.NewUA(sipgo.WithUserAgenTLSConfig(&tls.Config{RootCAs: pool}))
	if err != nil {
		t.Fatal(err)
	}
	defer ua.Close()
	cli, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	dest := sip.Uri{Scheme: "sip", Host: "127.0.0.1", Port: ep.tlsPort, UriParams: sip.NewParams()}
	dest.UriParams.Add("transport", "tls")
	req := sip.NewRequest(sip.OPTIONS, dest)
	req.SetTransport("TLS")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := cli.Do(ctx, req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("OPTIONS over TLS: %v %v", res, err)
	}
}

// freeTCPPort returns a TCP port that is free now.
func freeTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// mustParse parses a DER certificate.
func mustParse(t *testing.T, der []byte) *x509.Certificate {
	t.Helper()
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

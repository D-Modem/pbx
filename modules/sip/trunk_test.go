package sip

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/internal/buildinfo"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// TestMain keeps the tests off DNS: no trunk host resolves.
func TestMain(m *testing.M) {
	dnsLocator = fakeDNS{}
	os.Exit(m.Run())
}

// newProvider starts a test provider that listens on TCP or TLS.
//
//   - transport: "tcp" or "tls".
//   - cert: the server certificate for "tls".
func newProvider(t *testing.T, transport string, cert *tls.Certificate, ans answerOpts) *phone {
	t.Helper()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("test-provider"))
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := sipgo.NewServer(ua)
	var l net.Listener
	if transport == "tls" {
		l, err = tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{*cert}})
	} else {
		l, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	cli, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	p := &phone{cli: cli, srv: srv, user: "itsp", port: port, transport: transport,
		dialogs: sipgo.NewDialogClientCache(cli, sip.ContactHeader{Address: sip.Uri{User: "itsp", Host: "127.0.0.1", Port: port}})}
	p.answer(t, ans)
	if transport == "tls" {
		go srv.ServeTLS(l)
	} else {
		go srv.ServeTCP(l)
	}
	t.Cleanup(func() { ua.Close(); l.Close() })
	return p
}

// selfSigned makes a certificate for 127.0.0.1 and writes it as a PEM
// file. It returns the certificate and the path of the file.
func selfSigned(t *testing.T) (*tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test provider"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, path
}

// providerAuth is the digest account of the test providers.
func providerAuth() *auth {
	return newAuth("itsp", func(u string) (string, bool) { return "trunkpw", u == "acct" })
}

// waitRegister waits for the provider to accept a REGISTER and returns
// it with the digest user.
func waitRegister(t *testing.T, users <-chan string, reqs <-chan *sip.Request) (string, *sip.Request) {
	t.Helper()
	select {
	case u := <-users:
		return u, <-reqs
	case <-time.After(5 * time.Second):
		t.Fatal("D-PBX did not register with the trunk")
	}
	return "", nil
}

func TestTrunkTCPDial(t *testing.T) {
	reqs := make(chan *sip.Request, 4)
	provider := newProvider(t, "tcp", nil, answerOpts{code: 200, auth: providerAuth(), gotReq: reqs})
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Transport = "tcp"
	tc.FromDomain = "pbx.example.net"
	cfg.Trunks["itsp"] = tc
	ch, p1, _ := twoPhones(t, cfg, nil)

	dlg, m, err := dataCall(t, ch, p1, "15552234567", "a")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	req := <-reqs
	if req.Transport() != "TCP" {
		t.Errorf("INVITE came over %s, want TCP", req.Transport())
	}
	if h := req.From().Address.Host; h != "pbx.example.net" {
		t.Errorf("From host %q, want pbx.example.net", h)
	}
	checkUserAgent(t, req)
	echoFrames(t, m, 20)
}

func TestTrunkTLSRegister(t *testing.T) {
	cert, caFile := selfSigned(t)
	users, reqs := make(chan string, 4), make(chan *sip.Request, 4)
	provider := newProvider(t, "tls", cert, answerOpts{regAuth: providerAuth(), regUser: users, gotReq: reqs})
	cfg := trunkConfig(provider)
	cfg.TLSCA = caFile
	tc := cfg.Trunks["itsp"]
	tc.Transport, tc.Register = "tls", true
	tc.User, tc.AuthUser = "15550001111", "acct" // the account and the digest user differ
	cfg.Trunks["itsp"] = tc
	startPBX(t, cfg)

	u, req := waitRegister(t, users, reqs)
	if u != "acct" {
		t.Errorf("digest user %q, want acct", u)
	}
	if req.Transport() != "TLS" {
		t.Errorf("REGISTER came over %s, want TLS", req.Transport())
	}
	if to := req.To().Address.User; to != "15550001111" {
		t.Errorf("To user %q, want 15550001111", to)
	}
	checkUserAgent(t, req)
}

// checkUserAgent checks that a request of D-PBX has one User-Agent
// header with the product and the version.
//
//   - req: the request that the provider got.
func checkUserAgent(t *testing.T, req *sip.Request) {
	t.Helper()
	hs := req.GetHeaders("User-Agent")
	if want := buildinfo.UserAgent(); len(hs) != 1 || hs[0].Value() != want {
		t.Errorf("%s User-Agent %v, want one %q", req.Method, hs, want)
	}
}

func TestTrunkProxy(t *testing.T) {
	users, reqs := make(chan string, 4), make(chan *sip.Request, 4)
	provider := newProvider(t, "tcp", nil, answerOpts{regAuth: providerAuth(), regUser: users, gotReq: reqs})
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Proxy = tc.Host // the requests go to the proxy, not to the host
	tc.Host = "sip.example.net"
	tc.Transport, tc.Register = "tcp", true
	cfg.Trunks["itsp"] = tc
	startPBX(t, cfg)

	_, req := waitRegister(t, users, reqs)
	if h := req.Recipient.Host; h != "sip.example.net" {
		t.Errorf("request URI host %q, want sip.example.net", h)
	}
}

func TestTrunkIncomingMatch(t *testing.T) {
	provider := newPhone(t, "itsp", nil)
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Codecs = []string{"PCMA"}
	tc.Match = []string{"127.0.0.1"} // the test provider sends from a new port, not from Host
	cfg.Trunks["itsp"] = tc
	ch := startPBX(t, cfg) // no "trusted": the trunk matches 127.0.0.1

	// The provider calls 600 (an echo) with no authentication. The
	// trunk answers with its own codec, PCMA, before PCMU.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	offer := &sdp.Session{Origin: "itsp", ID: 1, Addr: m.LocalAddr(), Codecs: []sdp.Codec{sdp.PCMU, sdp.PCMA}, SendRecv: "sendrecv"}
	req := sip.NewRequest(sip.INVITE, uri(ch, "600"))
	req.SetBody(offer.Marshal())
	req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	dlg, err := provider.dialogs.WriteInvite(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{}); err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	dlg.Ack(ctx)
	ans, err := sdp.Parse(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	if ans.Codecs[0].Name != "PCMA" {
		t.Errorf("answer codec %s, want PCMA", ans.Codecs[0].Name)
	}
}

func TestNewTrunkConfig(t *testing.T) {
	noDNS := fakeDNS{}
	fixed := fakeDNS{a: map[string][]netip.Addr{"sip.example.net": {netip.MustParseAddr("192.0.2.10")}}}
	tr, err := newTrunk("a", TrunkConfig{Host: "sip.example.net", User: "u"}, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if tr.cfg.Transport != "udp" || tr.cfg.AuthUser != "u" || tr.cfg.FromDomain != "sip.example.net" || tr.port != 0 {
		t.Errorf("defaults: %+v port %d", tr.cfg, tr.port)
	}
	if !tr.matches(netip.MustParseAddrPort("192.0.2.10:5060")) || tr.matches(netip.MustParseAddrPort("192.0.2.11:5060")) ||
		tr.matches(netip.MustParseAddrPort("192.0.2.10:5062")) {
		t.Error("the default match is not the address and port of the host")
	}
	tr, err = newTrunk("b", TrunkConfig{Host: "192.0.2.1:5080", Proxy: "proxy.example.net", Match: []string{"198.51.100.0/24"}}, noDNS)
	if err != nil {
		t.Fatal(err)
	}
	if tr.port != 5080 || !tr.matches(netip.MustParseAddrPort("198.51.100.7:1234")) || tr.matches(netip.MustParseAddrPort("192.0.2.1:5080")) {
		t.Errorf("match %v port %d", tr.match, tr.port)
	}
	for _, bad := range []TrunkConfig{
		{},
		{Host: "h", Transport: "sctp"},
		{Host: "h:x"},
		{Host: "h:70000"},
		{Host: "h", Codecs: []string{"G729"}},
		{Host: "h", Match: []string{"not an address"}},
	} {
		if _, err := newTrunk("bad", bad, noDNS); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

// TestReconfigure adds a user and a trunk while D-PBX runs. A trunk
// that does not change keeps its state.
func TestReconfigure(t *testing.T) {
	users := make(chan string, 4)
	provider := newPhone(t, "itsp", &answerOpts{regAuth: providerAuth(), regUser: users})
	ch, _, _ := twoPhones(t, Config{}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// User 203 does not exist yet.
	p3 := newPhone(t, "203", nil)
	if res, err := p3.register(ctx, ch, "c"); err != nil || res.StatusCode != 403 {
		t.Fatalf("REGISTER before: %v %v", res, err)
	}
	tc := trunkConfig(provider).Trunks["itsp"]
	tc.Register = true
	if err := ch.Reconfigure(map[string]string{"201": "a", "202": "b", "203": "c"}, map[string]TrunkConfig{"itsp": tc}); err != nil {
		t.Fatal(err)
	}
	if res, err := p3.register(ctx, ch, "c"); err != nil || res.StatusCode != 200 {
		t.Fatalf("REGISTER after: %v %v", res, err)
	}
	select {
	case <-users:
	case <-time.After(5 * time.Second):
		t.Fatal("the new trunk did not register")
	}

	before, _ := ch.trunk("itsp")
	if err := ch.Reconfigure(map[string]string{"201": "a"}, map[string]TrunkConfig{"itsp": tc}); err != nil {
		t.Fatal(err)
	}
	if after, _ := ch.trunk("itsp"); after != before {
		t.Error("a trunk with the same configuration was made again")
	}
	if err := ch.Reconfigure(nil, map[string]TrunkConfig{"bad": {}}); err == nil {
		t.Error("no error for a trunk with no host")
	}
	if _, ok := ch.trunk("itsp"); !ok {
		t.Error("a failed Reconfigure changed the trunks")
	}
}

// TestTrunkUnregister removes a registered trunk and checks that D-PBX
// sends REGISTER with Expires: 0. A change that keeps the binding does
// not unregister.
func TestTrunkUnregister(t *testing.T) {
	users, reqs := make(chan string, 8), make(chan *sip.Request, 8)
	provider := newPhone(t, "itsp", &answerOpts{regAuth: providerAuth(), regUser: users, gotReq: reqs})
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Register = true
	cfg.Trunks["itsp"] = tc
	ch := startPBX(t, cfg)
	expires := func() string {
		t.Helper()
		_, req := waitRegister(t, users, reqs)
		return req.GetHeader("Expires").Value()
	}
	if e := expires(); e == "0" {
		t.Fatal("the first REGISTER has Expires: 0")
	}

	tc.MaxCalls = 3 // a new trunk with the same binding
	if err := ch.Reconfigure(nil, map[string]TrunkConfig{"itsp": tc}); err != nil {
		t.Fatal(err)
	}
	if e := expires(); e == "0" {
		t.Fatal("a change that keeps the binding unregistered the trunk")
	}

	if err := ch.Reconfigure(nil, nil); err != nil {
		t.Fatal(err)
	}
	if e := expires(); e != "0" {
		t.Fatalf("after the removal: Expires %s, want 0", e)
	}
}

// closedPort returns a TCP port on 127.0.0.1 that nothing listens on.
func closedPort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	return port
}

// TestTrunkSRVFailover gives a trunk two SRV records. The first server
// refuses connections, so that the REGISTER or the INVITE goes to the
// second one.
func TestTrunkSRVFailover(t *testing.T) {
	for _, register := range []bool{true, false} {
		t.Run(fmt.Sprint("register=", register), func(t *testing.T) { srvFailover(t, register) })
	}
}

// srvFailover runs TestTrunkSRVFailover with or without a registration.
func srvFailover(t *testing.T, register bool) {
	users, reqs := make(chan string, 8), make(chan *sip.Request, 8)
	provider := newProvider(t, "tcp", nil, answerOpts{code: 200, auth: providerAuth(), regAuth: providerAuth(), regUser: users, gotReq: reqs})
	old := dnsLocator
	dnsLocator = fakeDNS{
		srv: map[string][]*net.SRV{"_sip._tcp.carrier.test": {
			{Target: "dead.carrier.test.", Port: closedPort(t), Priority: 10},
			{Target: "live.carrier.test.", Port: uint16(provider.port), Priority: 20},
		}},
		a: map[string][]netip.Addr{
			"dead.carrier.test": {netip.MustParseAddr("127.0.0.1")},
			"live.carrier.test": {netip.MustParseAddr("127.0.0.1")},
		},
	}
	t.Cleanup(func() { dnsLocator = old })

	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Host, tc.Transport, tc.Register = "carrier.test", "tcp", register
	cfg.Trunks["itsp"] = tc
	ch, p1, _ := twoPhones(t, cfg, nil)

	if register {
		_, req := waitRegister(t, users, reqs)
		if h := req.Recipient.Host; h != "carrier.test" {
			t.Errorf("request URI host %q, want carrier.test", h)
		}
	}
	dlg, m, err := dataCall(t, ch, p1, "15552234567", "a")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	echoFrames(t, m, 5)
}

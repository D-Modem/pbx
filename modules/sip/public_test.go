package sip

import (
	"bytes"
	"crypto/tls"
	"net/netip"
	"sync"
	"testing"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/core"
)

// fakePublic is a source of the public address that the test changes.
type fakePublic struct {
	mu   sync.Mutex
	addr netip.Addr
	subs []func(netip.Addr)
}

func (f *fakePublic) PublicIP() netip.Addr {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addr
}

func (f *fakePublic) OnPublicIP(fn func(netip.Addr)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs = append(f.subs, fn)
	return func() {}
}

// set changes the address and tells the subscribers.
func (f *fakePublic) set(a netip.Addr) {
	f.mu.Lock()
	f.addr = a
	subs := f.subs
	f.mu.Unlock()
	for _, fn := range subs {
		fn(a)
	}
}

// TestPublicAuto sets "host": "auto". The REGISTER to the trunk has the
// public address in Contact, and a new public address makes D-PBX
// register again at once with it.
func TestPublicAuto(t *testing.T) {
	users, reqs := make(chan string, 8), make(chan *sip.Request, 8)
	provider := newProvider(t, "tcp", nil, answerOpts{regAuth: providerAuth(), regUser: users, gotReq: reqs})
	pub := &fakePublic{addr: netip.MustParseAddr("203.0.113.5")}
	cfg := trunkConfig(provider)
	cfg.Host = "auto"
	tc := cfg.Trunks["itsp"]
	tc.Transport, tc.Register = "tcp", true
	cfg.Trunks["itsp"] = tc
	ch := startPBXSwitch(t, cfg, map[string]core.Context{core.ContextLocal: {Routes: testRoutes}},
		func(sw *core.Switch) { sw.SetPublicIP(pub) })

	_, req := waitRegister(t, users, reqs)
	if h := req.Contact().Address.Host; h != "203.0.113.5" {
		t.Errorf("Contact host %q, want 203.0.113.5", h)
	}
	if a := ch.eps[0].offerAddr(); a != netip.MustParseAddr("203.0.113.5") {
		t.Errorf("SDP address %v", a)
	}

	pub.set(netip.MustParseAddr("203.0.113.6"))
	_, req = waitRegister(t, users, reqs)
	if h := req.Contact().Address.Host; h != "203.0.113.6" {
		t.Errorf("after the change: Contact host %q, want 203.0.113.6", h)
	}
	if h := ch.eps[0].contactHeader().Address.Host; h != "203.0.113.6" {
		t.Errorf("dialog Contact host %q", h)
	}
}

// fakeCert gives one certificate (module.Certificate).
type fakeCert struct{ c *tls.Certificate }

func (f fakeCert) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) { return f.c, nil }

// TestWebSocketACME opens a secure WebSocket with "acme": true. The
// socket serves the certificate of the host.
func TestWebSocketACME(t *testing.T) {
	cert, _ := selfSigned(t)
	cfg := Config{WebSocket: []WebSocketConfig{{Addr: "127.0.0.1:0", ACME: true}}}
	ch := startPBXSwitch(t, cfg, map[string]core.Context{core.ContextLocal: {Routes: testRoutes}},
		func(sw *core.Switch) { sw.SetCertificate(fakeCert{cert}) })
	ep := ch.eps[len(ch.eps)-1]
	if ep.transport != "wss" {
		t.Fatalf("transport %q, want wss", ep.transport)
	}
	conn, err := tls.Dial("tcp", ep.localAddr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := conn.ConnectionState().PeerCertificates[0].Raw; !bytes.Equal(got, cert.Certificate[0]) {
		t.Error("the socket does not serve the certificate of the host")
	}
}

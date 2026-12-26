package mgcp

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/mgcp"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/guard"
)

// routed is a call that the fake router got.
type routed struct {
	call module.Call
	dest string
}

// fakeRouter gives each call to a channel and holds it until the call
// ends.
type fakeRouter struct{ calls chan routed }

// Route records the call and waits for its end.
func (r *fakeRouter) Route(ctx context.Context, call module.Call, dest string) error {
	r.calls <- routed{call, dest}
	select {
	case <-call.(interface{ Ended() <-chan struct{} }).Ended():
	case <-ctx.Done():
	}
	return nil
}

// fakeGateway is a media gateway in a test: it records the commands
// of D-PBX and answers them.
type fakeGateway struct {
	t    *testing.T
	conn *mgcp.Conn
	rtp  *net.UDPConn
	cmds chan *mgcp.Message
	ca   netip.AddrPort
}

// newGateway starts a fake gateway.
func newGateway(t *testing.T) *fakeGateway {
	t.Helper()
	conn, err := mgcp.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	g := &fakeGateway{t: t, conn: conn, rtp: u, cmds: make(chan *mgcp.Message, 64)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); u.Close() })
	go conn.Serve(ctx, g.answer)
	return g
}

// answer records a command and answers it as a gateway does.
func (g *fakeGateway) answer(m *mgcp.Message, _ netip.AddrPort) *mgcp.Message {
	g.cmds <- m
	switch m.Verb {
	case mgcp.CRCX:
		ans := &sdp.Session{Origin: "gw", ID: 1, Addr: g.rtp.LocalAddr().(*net.UDPAddr).AddrPort(), Codecs: []sdp.Codec{sdp.PCMU}}
		r := &mgcp.Message{Code: 200, SDP: ans.Marshal()}
		return r.Set(mgcp.ConnectionID, "C1")
	case mgcp.DLCX:
		return &mgcp.Message{Code: 250, Text: "Deleted"}
	}
	return &mgcp.Message{Code: 200}
}

// expect returns the next command with the verb, and with signals that
// contain sig (any signals if sig is "-").
func (g *fakeGateway) expect(verb, sig string) *mgcp.Message {
	g.t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case m := <-g.cmds:
			if m.Verb == verb && (sig == "-" || strings.Contains(m.Get(mgcp.Signals), sig)) {
				return m
			}
		case <-deadline:
			g.t.Fatalf("no %s with %q", verb, sig)
		}
	}
}

// expectBoth returns when two commands came in any order, and returns
// the first one.
func (g *fakeGateway) expectBoth(verb1, sig1, verb2, sig2 string) *mgcp.Message {
	g.t.Helper()
	match := func(m *mgcp.Message, verb, sig string) bool {
		return m.Verb == verb && (sig == "-" || strings.Contains(m.Get(mgcp.Signals), sig))
	}
	var first *mgcp.Message
	second := false
	deadline := time.After(3 * time.Second)
	for first == nil || !second {
		select {
		case m := <-g.cmds:
			switch {
			case first == nil && match(m, verb1, sig1):
				first = m
			case match(m, verb2, sig2):
				second = true
			}
		case <-deadline:
			g.t.Fatalf("no %s %q and %s %q", verb1, sig1, verb2, sig2)
		}
	}
	return first
}

// notify sends a Notify to D-PBX.
func (g *fakeGateway) notify(endpoint, events string) {
	g.t.Helper()
	m := (&mgcp.Message{Verb: mgcp.NTFY, Endpoint: endpoint}).Set(mgcp.RequestID, "1").Set(mgcp.Observed, events)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r, err := g.conn.Send(ctx, m, g.ca)
	if err != nil || r.Code != 200 {
		g.t.Fatalf("notify %s: %+v %v", events, r, err)
	}
}

// newChannel starts a channel with a fake gateway of two lines.
func newChannel(t *testing.T) (*Channel, *fakeGateway, *fakeRouter) {
	t.Helper()
	g := newGateway(t)
	c, err := New(Config{Addr: "127.0.0.1:0", Gateways: []GatewayConfig{{
		Name: "gw.test", Addr: g.conn.LocalAddr().String(),
		Endpoints: []EndpointConfig{{Name: "aaln/1", User: "201", Label: "Lobby"}, {Name: "aaln/2", User: "202"}},
	}}, FirstDigit: 2, NextDigit: 1}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if g.ca, err = c.Listen(); err != nil {
		t.Fatal(err)
	}
	r := &fakeRouter{calls: make(chan routed, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Receive(ctx, r); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	// Each line gets a request for off hook.
	for range 2 {
		if m := g.expect(mgcp.RQNT, "-"); !strings.Contains(m.Get(mgcp.Requested), "L/hd") {
			t.Fatalf("first request: %+v", m.Params)
		}
	}
	return c, g, r
}

// checkAudio sends RTP both ways between the fake gateway and a call.
func checkAudio(t *testing.T, u *net.UDPConn, ep media.Endpoint, crcx *mgcp.Message) {
	t.Helper()
	offer, err := sdp.Parse(crcx.SDP)
	if err != nil {
		t.Fatal(err)
	}
	pkt := rtp.Packet{PayloadType: 0, Seq: 1, Timestamp: 160, SSRC: 9, Payload: make([]byte, 160)}
	if _, err := u.WriteToUDPAddrPort(pkt.Append(nil), offer.Addr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	f, err := ep.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	f.Release()
	out := media.NewFrame(ep.Format(), 160)
	out.Payload = out.Payload[:160]
	if err := ep.WriteFrame(ctx, out); err != nil {
		t.Fatal(err)
	}
	u.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1500)
	if n, _, err := u.ReadFromUDPAddrPort(buf); err != nil || n != 12+160 {
		t.Fatalf("gateway got %d bytes: %v", n, err)
	}
}

// TestOutgoing checks a call from a line: the dial tone, the digits,
// the route, the ringback, the connection, the audio and on hook.
func TestOutgoing(t *testing.T) {
	_, g, r := newChannel(t)
	g.notify("aaln/1@gw.test", "L/hd")
	if m := g.expect(mgcp.RQNT, "L/dl"); !strings.Contains(m.Get(mgcp.Requested), "D/") {
		t.Fatalf("dial request: %+v", m.Params)
	}
	for _, d := range []string{"2", "0", "2", "#"} {
		g.notify("aaln/1@gw.test", "D/"+d)
	}
	var rc routed
	select {
	case rc = <-r.calls:
	case <-time.After(3 * time.Second):
		t.Fatal("no route")
	}
	if rc.dest != "202" || rc.call.Caller().User != "201" || rc.call.Caller().Name != "Lobby" {
		t.Fatalf("route %q from %+v", rc.dest, rc.call.Caller())
	}
	rc.call.Ring(context.Background())
	g.expect(mgcp.RQNT, "L/rt")
	rc.call.Answer(context.Background())
	crcx := g.expect(mgcp.CRCX, "-")
	if crcx.Endpoint != "aaln/1@gw.test" || crcx.Get(mgcp.Mode) != "sendrecv" || !strings.Contains(crcx.Get(mgcp.Options), "PCMU") {
		t.Fatalf("crcx: %+v", crcx)
	}
	checkAudio(t, g.rtp, rc.call.Media(), crcx)

	g.notify("aaln/1@gw.test", "D/5")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if ev, err := rc.call.Media().ReadFrame(ctx); err != nil || !ev.Event {
		t.Fatalf("key: %v %v", ev, err)
	}

	g.notify("aaln/1@gw.test", "L/hu")
	select {
	case <-rc.call.(interface{ Ended() <-chan struct{} }).Ended():
	case <-time.After(3 * time.Second):
		t.Fatal("the call did not end")
	}
	// The delete and the request for off hook go at the same time.
	dlcx := g.expectBoth(mgcp.DLCX, "-", mgcp.RQNT, "L/vmwi(-)")
	if dlcx.Get(mgcp.ConnectionID) != "C1" || dlcx.Get(mgcp.CallID) != crcx.Get(mgcp.CallID) {
		t.Errorf("dlcx: %+v", dlcx.Params)
	}
}

// TestIncoming checks a call to a line: the ring with the caller ID,
// the answer, the audio, and the end from the far side.
func TestIncoming(t *testing.T) {
	c, g, _ := newChannel(t)
	type result struct {
		l   module.Leg
		err error
	}
	res := make(chan result, 1)
	go func() {
		l, err := c.Dial(context.Background(), "mgcp:202", module.DialOptions{From: "5551234", Caller: guard.Caller{Name: "Bob"}})
		res <- result{l, err}
	}()
	m := g.expect(mgcp.RQNT, "L/rg")
	if m.Endpoint != "aaln/2@gw.test" || !strings.Contains(m.Get(mgcp.Signals), `"5551234","Bob")`) {
		t.Fatalf("ring: %s %+v", m.Endpoint, m.Params)
	}
	if !c.InCall("202") {
		t.Error("InCall")
	}
	if _, err := c.Dial(context.Background(), "mgcp:202", module.DialOptions{}); !causeIs(err, 17) {
		t.Errorf("second call: %v", err)
	}
	g.notify("aaln/2@gw.test", "L/hd")
	var rs result
	select {
	case rs = <-res:
	case <-time.After(3 * time.Second):
		t.Fatal("no answer")
	}
	if rs.err != nil {
		t.Fatal(rs.err)
	}
	crcx := g.expect(mgcp.CRCX, "-")
	checkAudio(t, g.rtp, rs.l.Media(), crcx)
	rs.l.Hangup(context.Background(), 17)
	g.expectBoth(mgcp.DLCX, "-", mgcp.RQNT, "L/bz")
	g.notify("aaln/2@gw.test", "L/hu")
	g.expect(mgcp.RQNT, "L/vmwi")
}

// TestRestart checks RestartInProgress, the message waiting signal and
// an unknown endpoint.
func TestRestart(t *testing.T) {
	c, g, _ := newChannel(t)
	m := (&mgcp.Message{Verb: mgcp.RSIP, Endpoint: "*@gw.test"}).Set(mgcp.RestartMeth, "restart")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if r, err := g.conn.Send(ctx, m, g.ca); err != nil || r.Code != 200 {
		t.Fatalf("rsip: %+v %v", r, err)
	}
	g.expect(mgcp.RQNT, "L/vmwi(-)")
	g.expect(mgcp.RQNT, "L/vmwi(-)")

	c.SetMessageWaiting("201", 1, 0)
	if m := g.expect(mgcp.RQNT, "L/vmwi(+)"); m.Endpoint != "aaln/1@gw.test" {
		t.Errorf("mwi on %s", m.Endpoint)
	}

	bad := (&mgcp.Message{Verb: mgcp.NTFY, Endpoint: "aaln/9@gw.test"}).Set(mgcp.Observed, "L/hd")
	if r, err := g.conn.Send(ctx, bad, g.ca); err != nil || r.Code != mgcp.CodeUnknownEP {
		t.Errorf("unknown endpoint: %+v %v", r, err)
	}
	if u, ok := c.LocalUser("mgcp:202"); !ok || u != "202" {
		t.Errorf("LocalUser %q %v", u, ok)
	}
}

// TestMatchLocal checks the wildcards of endpoint names.
func TestMatchLocal(t *testing.T) {
	for _, tc := range []struct {
		p, n string
		ok   bool
	}{
		{"*", "aaln/1", true},
		{"aaln/*", "aaln/1", true},
		{"aaln/$", "aaln/2", true},
		{"aaln/1", "aaln/1", true},
		{"aaln/1", "aaln/2", false},
		{"aaln/s2/*", "aaln/s2/su0/0", true},
		{"aaln/s3/*", "aaln/s2/su0/0", false},
	} {
		if got := matchLocal(tc.p, tc.n); got != tc.ok {
			t.Errorf("%q %q: %v", tc.p, tc.n, got)
		}
	}
}

// TestConfig checks the errors of the configuration.
func TestConfig(t *testing.T) {
	ep := []EndpointConfig{{Name: "aaln/1", User: "1"}}
	for _, cfg := range []Config{
		{Gateways: []GatewayConfig{{Name: "", Endpoints: ep}}},
		{Gateways: []GatewayConfig{{Name: "gw", Endpoints: []EndpointConfig{{Name: "aaln/*", User: "1"}}}}},
		{Gateways: []GatewayConfig{{Name: "gw", Endpoints: []EndpointConfig{{Name: "aaln/1"}}}}},
		{Gateways: []GatewayConfig{{Name: "gw", Endpoints: ep}, {Name: "gw2", Endpoints: ep}}},
		{Codecs: []string{"G729"}},
	} {
		if _, err := New(cfg, nil); err == nil {
			t.Errorf("%+v: no error", cfg)
		}
	}
}

// causeIs tells if an error is a DialError with the cause.
func causeIs(err error, cause int) bool {
	var de *module.DialError
	return errors.As(err, &de) && de.Cause == cause
}

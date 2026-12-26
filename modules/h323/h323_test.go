package h323

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/h323"
	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/per"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// routed is a call that the fake router got.
type routed struct {
	call module.Call
	dest string
}

// fakeRouter gives each call to the test and holds it until the call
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

// fakeEP is the call signal connection of an endpoint in a test.
type fakeEP struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
	crv  uint16
	sess *rtp.Session // the RTP of the endpoint
}

// newChannel starts a channel with the endpoint 127.0.0.1 (user 201)
// and returns it with its address and its router.
//
//   - epAddr: the call signal address of the endpoint.
func newChannel(t *testing.T, epAddr string) (*Channel, string, *fakeRouter) {
	t.Helper()
	c, err := New(Config{Addr: "127.0.0.1:0", Endpoints: []EndpointConfig{{User: "201", Addr: epAddr, Name: "Alice"}}},
		slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	addr, err := c.Listen()
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRouter{calls: make(chan routed, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Receive(ctx, r); close(done) }()
	t.Cleanup(func() { cancel(); c.Close(); <-done })
	for i := 0; i < 100; i++ {
		if ctx, _ := c.routerCtx(); ctx != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return c, addr.String(), r
}

// newEP makes the fake endpoint on a connection, with an RTP session.
//
//   - conn: the call signal connection.
func newEP(t *testing.T, conn net.Conn) *fakeEP {
	t.Helper()
	s, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0, Latch: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); s.Close() })
	return &fakeEP{t: t, conn: conn, r: bufio.NewReader(conn), sess: s, crv: 77}
}

// send sends one call signal message.
//
//   - typ: the Q.931 type.
//   - pdu: the H323-UU-PDU.
//   - fromDst: true when the endpoint answers a call of D-PBX.
func (f *fakeEP) send(typ q931.Type, pdu h323.UUPDU, fromDst bool) {
	f.t.Helper()
	s := h323.Signal{Q931: q931.Message{CR: f.crv, FromDst: fromDst, Type: typ}, UI: h323.UserInformation{PDU: pdu}}
	b, err := s.Marshal()
	if err != nil {
		f.t.Fatal(err)
	}
	pkt, _ := h323.AppendTPKT(nil, b)
	if _, err := f.conn.Write(pkt); err != nil {
		f.t.Fatal(err)
	}
}

// next reads the next call signal message, and skips messages that
// carry only H.245 if keepH245 is false.
//
//   - want: the Q.931 type to expect.
func (f *fakeEP) next(want q931.Type) *h323.Signal {
	f.t.Helper()
	f.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	b, err := h323.ReadTPKT(f.r)
	if err != nil {
		f.t.Fatalf("waiting for %v: %v", want, err)
	}
	s, err := h323.ParseSignal(b)
	if err != nil {
		f.t.Fatal(err)
	}
	if s.Q931.Type != want {
		f.t.Fatalf("got %v, want %v", s.Q931.Type, want)
	}
	return s
}

// local gives the RTP address of the endpoint.
func (f *fakeEP) local() netip.AddrPort { return f.sess.LocalAddr() }

// enc encodes a PER value.
func enc(t *testing.T, v any) []byte {
	t.Helper()
	b, err := per.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// offerFast makes the Fast Start proposals of the endpoint for one
// codec: a channel from the endpoint and a channel to it.
//
//   - ulaw: true for G.711 µ-law, false for A-law.
func (f *fakeEP) offerFast(ulaw bool) [][]byte {
	cd := codecs["PCMU"]
	if !ulaw {
		cd = codecs["PCMA"]
	}
	rtcp := h323.MediaAddr(netip.AddrPortFrom(f.local().Addr(), f.local().Port()+1))
	tx := h323.OpenLogicalChannel{Channel: 1, Forward: h323.ForwardParameters{DataType: h323.DataType{Audio: audioCap(cd)},
		Multiplex: h323.MultiplexParameters{H2250: h2250(nil, rtcp)}}}
	rx := h323.OpenLogicalChannel{Channel: 2, Forward: h323.ForwardParameters{DataType: h323.DataType{Null: &perNull},
		Multiplex: h323.MultiplexParameters{None: &perNull}},
		Reverse: &h323.ReverseParameters{DataType: h323.DataType{Audio: audioCap(cd)},
			Multiplex: &h323.ReverseMultiplex{H2250: h2250(h323.MediaAddr(f.local()), rtcp)}}}
	return [][]byte{enc(f.t, &tx), enc(f.t, &rx)}
}

// setup sends a setup to the channel.
//
//   - dest: the called number.
//   - fast: the Fast Start proposals; nil for none.
func (f *fakeEP) setup(dest string, fast [][]byte) {
	f.send(q931.MsgSetup, h323.UUPDU{Body: h323.Body{Setup: &h323.Setup{ProtocolIdentifier: h323.ProtocolID,
		SourceInfo: h323.EndpointType{Terminal: &h323.InfoBlock{}}, DestinationAddress: []h323.AliasAddress{h323.Digits(dest)},
		ConferenceID: make([]byte, 16), CallIdentifier: h323.CallIdentifier{GUID: make([]byte, 16)},
		FastStart: fast}}, H245Tunnelling: true}, false)
}

// mediaFromFast takes the RTP address of D-PBX from a Fast Start
// answer.
//
//   - list: the fastStart of the answer.
func mediaFromFast(t *testing.T, list [][]byte) netip.AddrPort {
	t.Helper()
	for _, olc := range h323.FastStart(list) {
		if olc.Forward.DataType.Audio != nil && olc.Forward.Multiplex.H2250 != nil {
			return olc.Forward.Multiplex.H2250.MediaChannel.AddrPort()
		}
	}
	t.Fatalf("no media address in the fast start answer (%d)", len(list))
	return netip.AddrPort{}
}

// checkAudio sends a frame each way between the endpoint and the
// audio of D-PBX, and checks that each one arrives.
//
//   - ep: the audio of the D-PBX call.
func checkAudio(t *testing.T, f *fakeEP, ep media.Endpoint) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	fr := media.NewFrame(ep.Format(), 160)
	fr.Payload[0] = 0x42
	if err := f.sess.WriteFrame(ctx, fr); err != nil {
		t.Fatal(err)
	}
	got, err := ep.ReadFrame(ctx)
	if err != nil || got.Payload[0] != 0x42 {
		t.Fatalf("audio to D-PBX: %v", err)
	}
	fr2 := media.NewFrame(ep.Format(), 160)
	fr2.Payload[0] = 0x24
	if err := ep.WriteFrame(ctx, fr2); err != nil {
		t.Fatal(err)
	}
	got, err = f.sess.ReadFrame(ctx)
	if err != nil || got.Payload[0] != 0x24 {
		t.Fatalf("audio from D-PBX: %v", err)
	}
}

// TestIncomingFastStart tests a call from an endpoint with Fast Start.
func TestIncomingFastStart(t *testing.T) {
	_, addr, r := newChannel(t, "127.0.0.1")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	f := newEP(t, conn)
	f.setup("600", f.offerFast(true))
	f.next(q931.MsgCallProceeding)
	var call module.Call
	select {
	case rc := <-r.calls:
		if rc.dest != "600" {
			t.Fatalf("dest %q", rc.dest)
		}
		call = rc.call
	case <-time.After(3 * time.Second):
		t.Fatal("no call")
	}
	if c := call.Caller(); c.User != "201" || c.Name != "Alice" || !c.Authenticated {
		t.Fatalf("caller %+v", c)
	}
	call.Ring(context.Background())
	al := f.next(q931.MsgAlerting)
	f.sess.SetRemote(mediaFromFast(t, al.UI.PDU.Body.Alerting.FastStart))
	call.Answer(context.Background())
	f.next(q931.MsgConnect)
	checkAudio(t, f, call.Media())
	// A key in H.245, in the call signals.
	key := h323.Control{Indication: &h323.Indication{UserInput: &h323.UserInput{Signal: &h323.KeySignal{SignalType: "5"}}}}
	f.send(q931.MsgFacility, h323.UUPDU{Body: h323.Body{Facility: &h323.Facility{ProtocolIdentifier: h323.ProtocolID,
		Reason: h323.FacilityUndefined, CallIdentifier: h323.CallIdentifier{GUID: make([]byte, 16)}}},
		H245Tunnelling: true, H245Control: [][]byte{enc(t, &key)}}, false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ev, err := call.Media().ReadFrame(ctx)
	if err != nil || !ev.Event {
		t.Fatalf("key: %v %+v", err, ev)
	}
	f.send(q931.MsgReleaseComplete, h323.UUPDU{Body: h323.Body{ReleaseComplete: &h323.ReleaseComplete{
		ProtocolIdentifier: h323.ProtocolID, CallIdentifier: h323.CallIdentifier{GUID: make([]byte, 16)}}}, H245Tunnelling: true}, false)
	select {
	case <-call.(*inCall).Ended():
	case <-time.After(3 * time.Second):
		t.Fatal("the call did not end")
	}
}

// fakeServer is an endpoint that takes calls from D-PBX.
type fakeServer struct {
	ln net.Listener
}

// listenEP opens the call signal listener of a fake endpoint.
func listenEP(t *testing.T) *fakeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return &fakeServer{ln: ln}
}

// accept takes the connection of a call of D-PBX and reads its setup.
func (s *fakeServer) accept(t *testing.T) (*fakeEP, *h323.Signal) {
	t.Helper()
	s.ln.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	conn, err := s.ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	f := newEP(t, conn)
	setup := f.next(q931.MsgSetup)
	f.crv = setup.Q931.CR
	return f, setup
}

// dialResult is the result of Dial in a goroutine.
type dialResult struct {
	leg module.Leg
	err error
}

// TestOutgoingFastStart tests a call to an endpoint with Fast Start.
func TestOutgoingFastStart(t *testing.T) {
	srv := listenEP(t)
	c, _, _ := newChannel(t, srv.ln.Addr().String())
	res := make(chan dialResult, 1)
	go func() {
		leg, err := c.Dial(context.Background(), "h323:201", module.DialOptions{From: "200", Formats: []media.Format{media.G711a20, media.G711u20}})
		res <- dialResult{leg, err}
	}()
	f, setup := srv.accept(t)
	su := setup.UI.PDU.Body.Setup
	if got := su.DestinationAddress[0].String(); got != "201" {
		t.Fatalf("destination %q", got)
	}
	if su.SourceAddress[0].String() != "200" {
		t.Fatalf("source %v", su.SourceAddress)
	}
	// The proposals are A-law first: the order of the formats.
	props := h323.FastStart(su.FastStart)
	if len(props) != 4 || props[0].Forward.DataType.Audio.G711Alaw64k == nil {
		t.Fatalf("proposals %+v", props)
	}
	// The endpoint takes A-law: the channel from D-PBX gets the RTP
	// address of the endpoint, and the channel to D-PBX is as offered.
	tx, rx := props[0], props[1]
	tx.Forward.Multiplex.H2250.MediaChannel = h323.MediaAddr(f.local())
	f.sess.Configure(media.G711a20, 8, 0, 0, rx.Reverse.Multiplex.H2250.MediaChannel.AddrPort())
	answer := [][]byte{enc(t, &tx), enc(t, &rx)}
	f.send(q931.MsgAlerting, h323.UUPDU{Body: h323.Body{Alerting: &h323.Alerting{ProtocolIdentifier: h323.ProtocolID,
		CallIdentifier: su.CallIdentifier, FastStart: answer}}, H245Tunnelling: true}, true)
	f.send(q931.MsgConnect, h323.UUPDU{Body: h323.Body{Connect: &h323.Connect{ProtocolIdentifier: h323.ProtocolID,
		ConferenceID: su.ConferenceID, CallIdentifier: su.CallIdentifier}}, H245Tunnelling: true}, true)
	var r dialResult
	select {
	case r = <-res:
	case <-time.After(3 * time.Second):
		t.Fatal("no answer")
	}
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.leg.Media().Format().Codec != media.G711a20.Codec {
		t.Fatalf("codec %v", r.leg.Media().Format())
	}
	if !c.InCall("201") {
		t.Fatal("not in a call")
	}
	checkAudio(t, f, r.leg.Media())
	r.leg.Hangup(context.Background(), 16)
	rel := f.next(q931.MsgReleaseComplete)
	if causeOf(rel) != 16 {
		t.Fatalf("cause %d", causeOf(rel))
	}
}

// TestOutgoingBusy tests a call that the endpoint refuses as busy.
func TestOutgoingBusy(t *testing.T) {
	srv := listenEP(t)
	c, _, _ := newChannel(t, srv.ln.Addr().String())
	res := make(chan dialResult, 1)
	go func() {
		leg, err := c.Dial(context.Background(), "h323:201", module.DialOptions{})
		res <- dialResult{leg, err}
	}()
	f, setup := srv.accept(t)
	reason := h323.ReasonInConf
	f.send(q931.MsgReleaseComplete, h323.UUPDU{Body: h323.Body{ReleaseComplete: &h323.ReleaseComplete{
		ProtocolIdentifier: h323.ProtocolID, Reason: &reason, CallIdentifier: setup.UI.PDU.Body.Setup.CallIdentifier}}}, true)
	r := <-res
	de, ok := r.err.(*module.DialError)
	if !ok || de.Cause != 17 {
		t.Fatalf("got %v", r.err)
	}
	if _, err := c.Dial(context.Background(), "h323:999", module.DialOptions{}); err == nil {
		t.Fatal("an unknown user was called")
	}
}

// h245Peer is the H.245 side of a fake endpoint: in the call signals
// or on a separate connection.
type h245Peer struct {
	t    *testing.T
	f    *fakeEP
	conn net.Conn // nil for tunnelling
	r    *bufio.Reader
	in   [][]byte // messages that came but were not read
}

// read gives the next H.245 message.
func (p *h245Peer) read() h323.Control {
	p.t.Helper()
	for len(p.in) == 0 {
		if p.conn != nil {
			p.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			b, err := h323.ReadTPKT(p.r)
			if err != nil {
				p.t.Fatal(err)
			}
			p.in = append(p.in, b)
			continue
		}
		s := p.f.next(q931.MsgFacility)
		p.in = append(p.in, s.UI.PDU.H245Control...)
	}
	var m h323.Control
	if err := per.Unmarshal(p.in[0], &m); err != nil {
		p.t.Fatal(err)
	}
	p.in = p.in[1:]
	return m
}

// write sends an H.245 message.
func (p *h245Peer) write(m h323.Control, fromDst bool) {
	p.t.Helper()
	b := enc(p.t, &m)
	if p.conn != nil {
		pkt, _ := h323.AppendTPKT(nil, b)
		p.conn.Write(pkt)
		return
	}
	p.f.send(q931.MsgFacility, h323.UUPDU{Body: h323.Body{Facility: &h323.Facility{ProtocolIdentifier: h323.ProtocolID,
		Reason: h323.FacilityUndefined, CallIdentifier: h323.CallIdentifier{GUID: make([]byte, 16)}}},
		H245Tunnelling: true, H245Control: [][]byte{b}}, fromDst)
}

// negotiate runs the H.245 of the endpoint after the connect: the
// capabilities, the determination and the audio channels. It returns
// when both channels are open.
//
//   - fromDst: true when the endpoint answers a call of D-PBX.
func (p *h245Peer) negotiate(fromDst bool) {
	p.t.Helper()
	tcs := p.read()
	if tcs.Request == nil || tcs.Request.CapabilitySet == nil {
		p.t.Fatalf("got %+v, want a capability set", tcs)
	}
	if a := tcs.Request.CapabilitySet.CapabilityTable[0].Capability.ReceiveAudio; a == nil || a.G711Ulaw64k == nil {
		p.t.Fatalf("capabilities %+v", tcs.Request.CapabilitySet)
	}
	msd := p.read()
	if msd.Request == nil || msd.Request.MasterSlave == nil {
		p.t.Fatalf("got %+v, want a determination", msd)
	}
	n := 20
	p.write(h323.Control{Request: &h323.Request{CapabilitySet: &h323.TerminalCapabilitySet{SequenceNumber: 9,
		ProtocolIdentifier: h323.H245ProtocolID, CapabilityTable: []h323.CapabilityTableEntry{
			{Number: 1, Capability: &h323.Capability{ReceiveAudio: &h323.AudioCapability{G711Ulaw64k: &n}}}}}}}, fromDst)
	p.write(h323.Control{Response: &h323.Response{CapabilitySetAck: &h323.SequenceNumber{Number: 1}}}, fromDst)
	p.write(h323.Control{Response: &h323.Response{MasterSlaveAck: &h323.MasterSlaveAck{Decision: h323.DecisionMaster}}}, fromDst)
	rtcp := h323.MediaAddr(netip.AddrPortFrom(p.f.local().Addr(), p.f.local().Port()+1))
	p.write(h323.Control{Request: &h323.Request{OpenLogicalChannel: &h323.OpenLogicalChannel{Channel: 7,
		Forward: h323.ForwardParameters{DataType: h323.DataType{Audio: &h323.AudioCapability{G711Ulaw64k: &n}},
			Multiplex: h323.MultiplexParameters{H2250: h2250(nil, rtcp)}}}}}, fromDst)
	var ack, open bool
	for !ack || !open {
		m := p.read()
		switch {
		case m.Response != nil && m.Response.CapabilitySetAck != nil:
			if m.Response.CapabilitySetAck.Number != 9 {
				p.t.Fatalf("ack of sequence %d", m.Response.CapabilitySetAck.Number)
			}
		case m.Response != nil && m.Response.OpenLogicalChannelAck != nil:
			fa := m.Response.OpenLogicalChannelAck.ForwardAck
			p.f.sess.SetRemote(fa.H2250.MediaChannel.AddrPort())
			ack = true
		case m.Request != nil && m.Request.OpenLogicalChannel != nil:
			olc := m.Request.OpenLogicalChannel
			sid := 1
			p.write(h323.Control{Response: &h323.Response{OpenLogicalChannelAck: &h323.OpenLogicalChannelAck{
				Channel: olc.Channel, ForwardAck: &h323.ForwardAck{H2250: &h323.H2250AckParameters{SessionID: &sid,
					MediaChannel: h323.MediaAddr(p.f.local())}}}}}, fromDst)
			open = true
		}
	}
}

// TestIncomingTunnelled tests a call from an endpoint with no Fast
// Start: H.245 goes in the call signals.
func TestIncomingTunnelled(t *testing.T) {
	_, addr, r := newChannel(t, "127.0.0.1")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	f := newEP(t, conn)
	f.setup("600", nil)
	f.next(q931.MsgCallProceeding)
	rc := <-r.calls
	rc.call.Answer(context.Background())
	f.next(q931.MsgConnect)
	p := &h245Peer{t: t, f: f}
	p.negotiate(false)
	checkAudio(t, f, rc.call.Media())
	rc.call.Hangup(context.Background(), 16)
	for {
		f.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		b, err := h323.ReadTPKT(f.r)
		if err != nil {
			t.Fatal(err)
		}
		if s, _ := h323.ParseSignal(b); s != nil && s.Q931.Type == q931.MsgReleaseComplete {
			break
		}
	}
}

// TestOutgoingSeparateH245 tests a call to an endpoint that gives an
// H.245 address in the connect and no Fast Start.
func TestOutgoingSeparateH245(t *testing.T) {
	srv := listenEP(t)
	c, _, _ := newChannel(t, srv.ln.Addr().String())
	res := make(chan dialResult, 1)
	go func() {
		leg, err := c.Dial(context.Background(), "h323:201", module.DialOptions{Formats: []media.Format{media.G711u20}})
		res <- dialResult{leg, err}
	}()
	f, setup := srv.accept(t)
	su := setup.UI.PDU.Body.Setup
	hln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hln.Close()
	f.send(q931.MsgConnect, h323.UUPDU{Body: h323.Body{Connect: &h323.Connect{ProtocolIdentifier: h323.ProtocolID,
		H245Address:  h323.IPAddr(hln.Addr().(*net.TCPAddr).AddrPort()),
		ConferenceID: su.ConferenceID, CallIdentifier: su.CallIdentifier}}}, true)
	r := <-res
	if r.err != nil {
		t.Fatal(r.err)
	}
	hln.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	hc, err := hln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer hc.Close()
	p := &h245Peer{t: t, f: f, conn: hc, r: bufio.NewReader(hc)}
	p.negotiate(true)
	checkAudio(t, f, r.leg.Media())
	r.leg.Hangup(context.Background(), 16)
	end := p.read()
	for end.Indication != nil {
		end = p.read()
	}
	if end.Command == nil || end.Command.EndSession == nil {
		t.Fatalf("got %+v, want end session", end)
	}
	f.next(q931.MsgReleaseComplete)
}

// TestUnknownAddress tests that a connection from an address that is
// not an endpoint is closed.
func TestUnknownAddress(t *testing.T) {
	_, addr, _ := newChannel(t, "127.0.0.2")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("the connection is open")
	}
}

// TestConfig tests the checks of the configuration.
func TestConfig(t *testing.T) {
	for _, cfg := range []Config{
		{Endpoints: []EndpointConfig{{User: "", Addr: "192.0.2.1"}}},
		{Endpoints: []EndpointConfig{{User: "a", Addr: "host.example"}}},
		{Endpoints: []EndpointConfig{{User: "a", Addr: "192.0.2.1"}, {User: "a", Addr: "192.0.2.2"}}},
		{Endpoints: []EndpointConfig{{User: "a", Addr: "192.0.2.1"}, {User: "b", Addr: "192.0.2.1:1721"}}},
		{Codecs: []string{"G729"}},
	} {
		if _, err := New(cfg, nil); err == nil {
			t.Errorf("no error for %+v", cfg)
		}
	}
	c, err := New(Config{Endpoints: []EndpointConfig{{User: "a", Addr: "[2001:db8::1]:1721"}}}, nil)
	if err != nil || c.byUser["a"].addr.Port() != 1721 {
		t.Fatal(err)
	}
}

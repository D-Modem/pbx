package q931

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// wire is a data link that gives each message to the far end, with no
// layer 2.
type wire struct {
	in  chan []byte
	far *wire
}

func (w *wire) Send(msg []byte) error {
	w.far.in <- append([]byte(nil), msg...)
	return nil
}

func (w *wire) Messages() <-chan []byte { return w.in }

// spans makes a user span and a network span on a wire.
func spans(t *testing.T, pri bool, chans []int) (user, network *Span, uin, nin chan *Call) {
	a, b := &wire{in: make(chan []byte, 64)}, &wire{in: make(chan []byte, 64)}
	a.far, b.far = b, a
	uin, nin = make(chan *Call, 4), make(chan *Call, 4)
	user = NewSpan(Config{PRI: pri, Channels: chans}, a, func(c *Call) { uin <- c })
	network = NewSpan(Config{Network: true, PRI: pri, Channels: chans}, b, func(c *Call) { nin <- c })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go user.Run(ctx)
	go network.Run(ctx)
	return
}

// event waits for the next event of a call.
func event(t *testing.T, c *Call) Event {
	t.Helper()
	select {
	case ev := <-c.Events():
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

// idle waits until a span has no calls.
func idle(t *testing.T, s *Span) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, _ := s.Calls()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d calls left", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMessageRoundTrip(t *testing.T) {
	m := Message{CRLen: 2, CR: 0x1234, FromDst: true, Type: MsgSetup}
	m.Add(IEBearer, Bearer{Transfer: TransferSpeech}.Append(nil))
	m.Add(IEChannel, Channel{Exclusive: true, Number: 17}.Append(nil, true))
	m.Add(IECalled, Number{Digits: "5551000", Type: NumNational, Plan: 1}.AppendCalled(nil))
	m.Add(IECalling, Number{Digits: "200", Type: NumSubscriber, Plan: 1, Restricted: true}.AppendCalling(nil))
	m.Add(IESendComplete, nil)
	b := m.Append(nil)
	d, err := Decode(b)
	if err != nil || d.CR != 0x1234 || !d.FromDst || d.Type != MsgSetup || len(d.IEs) != 5 {
		t.Fatalf("%+v %v", d, err)
	}
	ch, _ := ParseChannel(d.Get(IEChannel))
	called, _ := ParseNumber(d.Get(IECalled))
	calling, _ := ParseNumber(d.Get(IECalling))
	bc, _ := ParseBearer(d.Get(IEBearer))
	if ch != (Channel{Exclusive: true, Number: 17}) || called.Digits != "5551000" || called.Type != NumNational || calling.Digits != "200" || !calling.Restricted || bc.ULaw || bc.Transfer != TransferSpeech || d.Get(IESendComplete) == nil {
		t.Errorf("%+v %+v %+v %+v", ch, called, calling, bc)
	}
	// A SETUP from a capture of a basic rate line: CR 1, speech
	// A-law, B1 preferred, called 123.
	cap := []byte{0x08, 0x01, 0x01, 0x05, 0x04, 0x03, 0x80, 0x90, 0xa3, 0x18, 0x01, 0x81, 0x70, 0x04, 0x81, '1', '2', '3'}
	d, err = Decode(cap)
	if err != nil {
		t.Fatal(err)
	}
	ch, _ = ParseChannel(d.Get(IEChannel))
	called, _ = ParseNumber(d.Get(IECalled))
	if d.CR != 1 || d.FromDst || ch != (Channel{Number: 1}) || called.Digits != "123" {
		t.Errorf("%+v %+v %+v", d, ch, called)
	}
	if !bytes.Equal(Channel{Number: 1}.Append(nil, false), []byte{0x81}) {
		t.Error("channel B1")
	}
	// The channel of a call with no B channel: 0xac on a primary rate
	// line, 0x8c on a basic rate line (ECMA-165 7.3).
	for _, pri := range []bool{true, false} {
		b := Channel{Exclusive: true, DChannel: true}.Append(nil, pri)
		if ch, err := ParseChannel(b); err != nil || !ch.DChannel || ch.Number != 0 || (pri && b[0] != 0xac) || (!pri && b[0] != 0x8c) {
			t.Errorf("D channel %x: %+v %v", b, ch, err)
		}
	}
	for _, bad := range [][]byte{{0x08}, {0x09, 0, 5}, {0x08, 1, 1, 5, 0x70, 9, '1'}} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("% x accepted", bad)
		}
	}
}

func TestCall(t *testing.T) {
	for _, pri := range []bool{true, false} {
		chans := []int{1, 2}
		if pri {
			chans = []int{1, 2, 3, 17, 18}
		}
		user, network, _, nin := spans(t, pri, chans)
		out, err := user.Originate(Setup{Called: Number{Digits: "600", Plan: 1}, Bearer: Bearer{Transfer: TransferDigital}})
		if err != nil {
			t.Fatal(err)
		}
		in := <-nin
		if in.Setup.Called.Digits != "600" || in.Setup.Bearer.Transfer != TransferDigital || in.Channel != out.Channel {
			t.Errorf("pri %v: incoming %+v on %d, outgoing on %d", pri, in.Setup, in.Channel, out.Channel)
		}
		in.Alert()
		if ev := event(t, out); ev.Kind != Ringing {
			t.Errorf("event %+v", ev)
		}
		in.Answer()
		if ev := event(t, out); ev.Kind != Answered {
			t.Errorf("event %+v", ev)
		}
		in.Release(16)
		if ev := event(t, out); ev.Kind != Released || ev.Cause != 16 {
			t.Errorf("event %+v", ev)
		}
		idle(t, user)
		idle(t, network)
	}
}

func TestBusyAndChannels(t *testing.T) {
	user, network, uin, _ := spans(t, false, []int{1, 2})
	// The network calls the user twice: both B channels.
	a, err := network.Originate(Setup{Called: Number{Digits: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := network.Originate(Setup{Called: Number{Digits: "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if a.Channel == b.Channel {
		t.Fatal("same channel")
	}
	if _, err := network.Originate(Setup{Called: Number{Digits: "3"}}); err != ErrNoChannel {
		t.Errorf("err %v", err)
	}
	ia, ib := <-uin, <-uin
	if ia.Channel != a.Channel {
		ia, ib = ib, ia
	}
	ia.Release(17)
	if ev := event(t, a); ev.Kind != Released || ev.Cause != 17 {
		t.Errorf("event %+v", ev)
	}
	ib.Release(16)
	event(t, b)
	idle(t, network)
	idle(t, user)
}

func TestRestartAndUnknown(t *testing.T) {
	user, network, _, nin := spans(t, true, []int{1, 2})
	out, _ := user.Originate(Setup{Called: Number{Digits: "1"}})
	<-nin
	// The network restarts all channels.
	network.dl.Send(Message{CRLen: 2, Type: MsgRestart, IEs: []IE{{IERestart, []byte{0x87}}}}.Append(nil))
	if ev := event(t, out); ev.Kind != Released {
		t.Errorf("event %+v", ev)
	}
	idle(t, user)
	// A message for an unknown call gets RELEASE COMPLETE with cause
	// 81 (invalid call reference value).
	w := &wire{in: make(chan []byte, 4)}
	w.far = &wire{in: make(chan []byte, 4)}
	s := NewSpan(Config{PRI: true, Channels: []int{1}}, w, nil)
	s.handle(Message{CRLen: 2, CR: 99, Type: MsgAlerting})
	r, _ := Decode(<-w.far.in)
	c, _ := ParseCause(r.Get(IECause))
	if r.Type != MsgReleaseComplete || r.CR != 99 || !r.FromDst || c.Value != 81 {
		t.Errorf("%+v %+v", r, c)
	}
}

func TestSetupTimeout(t *testing.T) {
	old := T303
	T303 = 20 * time.Millisecond
	defer func() { T303 = old }()
	dead := &wire{in: make(chan []byte, 64)}
	dead.far = &wire{in: make(chan []byte, 64)}
	s := NewSpan(Config{PRI: true, Channels: []int{1}}, dead, nil)
	c, err := s.Originate(Setup{Called: Number{Digits: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if ev := event(t, c); ev.Kind != Released || ev.Cause != 102 {
		t.Errorf("event %+v", ev)
	}
	if n := len(dead.far.in); n != 2 {
		t.Errorf("%d SETUP sent", n)
	}
}

func BenchmarkSetup(b *testing.B) {
	m := Message{CRLen: 2, CR: 5, Type: MsgSetup}
	m.Add(IEBearer, Bearer{}.Append(nil)).Add(IEChannel, Channel{Exclusive: true, Number: 3}.Append(nil, true)).
		Add(IECalled, Number{Digits: "15551000", Plan: 1}.AppendCalled(nil))
	buf := make([]byte, 0, 64)
	b.ReportAllocs()
	for b.Loop() {
		buf = m.Append(buf[:0])
		d, _ := Decode(buf)
		ParseNumber(d.Get(IECalled))
	}
}

// TestBearerRateAdaption checks the layer 1 protocol, the mode and the
// user rate of a bearer capability and a low layer compatibility, and
// the protocol of the data call.
func TestBearerRateAdaption(t *testing.T) {
	// UDI, 64 kbit/s, V.110, asynchronous at 9600 bit/s (octet 5a),
	// then octets 5b to 5d.
	v110, err := ParseBearer([]byte{0x88, 0x90, 0x21, 0x48, 0x01, 0xbb})
	if err != nil {
		t.Fatal(err)
	}
	if v110.Layer1 != Layer1V110 || !v110.Async || v110.Rate != 9600 {
		t.Errorf("V.110: %+v", v110)
	}
	if got := v110.DataProtocol(); got != "v110 9600 async" {
		t.Errorf("V.110 protocol %q", got)
	}
	v120, _ := ParseBearer([]byte{0x88, 0x90, 0xa8})
	if v120.Layer1 != Layer1V120 || v120.DataProtocol() != "v120" {
		t.Errorf("V.120: %+v", v120)
	}
	plain, _ := ParseBearer([]byte{0x88, 0x90})
	speech, _ := ParseBearer([]byte{0x80, 0x90, 0xa2})
	if plain.DataProtocol() != "" || !speech.ULaw || speech.Layer1 != Layer1ULaw {
		t.Errorf("plain %+v, speech %+v", plain, speech)
	}
	// The low layer compatibility wins; a speech call has no protocol.
	st := Setup{Bearer: plain, LowLayer: &v120}
	if st.DataProtocol() != "v120" {
		t.Errorf("UDI with V.120 in the LLC: %q", st.DataProtocol())
	}
	st = Setup{Bearer: v110, LowLayer: &plain}
	if st.DataProtocol() != "v110 9600 async" {
		t.Errorf("V.110 in the bearer, no protocol in the LLC: %q", st.DataProtocol())
	}
	if (Setup{Bearer: speech, LowLayer: &v120}).DataProtocol() != "" {
		t.Error("a speech call has a data protocol")
	}
}

// TestFacility checks the messages of supplementary services (Q.932):
// a facility element in DISCONNECT, a REGISTER with FACILITY on both
// sides, and a facility element in SETUP.
func TestFacility(t *testing.T) {
	user, network, _, nin := spans(t, true, []int{1, 2})
	offer, req, res := []byte{0x91, 1}, []byte{0x91, 2}, []byte{0x91, 3}

	out, err := user.Originate(Setup{Called: Number{Digits: "600", Plan: 1}, Bearer: Bearer{Transfer: TransferSpeech}})
	if err != nil {
		t.Fatal(err)
	}
	in := <-nin
	in.ReleaseFacility(17, offer)
	if ev := event(t, out); ev.Kind != Released || ev.Cause != 17 || !bytes.Equal(ev.Facility, offer) {
		t.Fatalf("DISCONNECT: %+v", ev)
	}

	link, err := user.Register(req)
	if err != nil {
		t.Fatal(err)
	}
	nl := <-nin
	if !nl.Register || nl.Channel != 0 || !bytes.Equal(nl.Setup.Facility, req) {
		t.Fatalf("REGISTER: %+v", nl)
	}
	nl.SendFacility(res)
	if ev := event(t, link); ev.Kind != Facility || !bytes.Equal(ev.Facility, res) {
		t.Fatalf("FACILITY: %+v", ev)
	}
	recall, err := user.Originate(Setup{Called: Number{Digits: "600", Plan: 1}, Bearer: Bearer{Transfer: TransferSpeech}, Facility: req})
	if err != nil {
		t.Fatal(err)
	}
	if in := <-nin; !bytes.Equal(in.Setup.Facility, req) || in.Register {
		t.Fatalf("SETUP: %+v", in.Setup)
	} else {
		in.Release(16)
	}
	event(t, recall)
	link.Release(16)
	if ev := event(t, nl); ev.Kind != Released {
		t.Fatalf("link: %+v", ev)
	}
	idle(t, user)
	idle(t, network)
}

func TestSignal(t *testing.T) {
	user, network, _, nin := spans(t, true, []int{1})
	req, res := []byte{0x9f, 1}, []byte{0x9f, 2}
	// The only B channel is in use: a signalling connection needs none.
	busy, err := user.Originate(Setup{Called: Number{Digits: "600", Plan: 1}, Bearer: Bearer{Transfer: TransferSpeech}})
	if err != nil {
		t.Fatal(err)
	}
	<-nin
	sig, err := user.Signal(Setup{Called: Number{Digits: "4201"}, Facility: req})
	if err != nil {
		t.Fatal(err)
	}
	in := <-nin
	if !in.Signal || in.Channel != 0 || in.Setup.Called.Digits != "4201" || !bytes.Equal(in.Setup.Facility, req) {
		t.Fatalf("SETUP: %+v", in)
	}
	in.ReleaseFacility(16, res)
	if ev := event(t, sig); ev.Kind != Released || !bytes.Equal(ev.Facility, res) {
		t.Fatalf("answer: %+v", ev)
	}
	busy.Release(16)
	idle(t, user)
	idle(t, network)
}

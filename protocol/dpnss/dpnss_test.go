package dpnss

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pipe is one end of a simulated D channel.
type pipe struct {
	in, out chan []byte
	done    chan struct{}
	once    sync.Once
	drop    atomic.Pointer[func(b []byte) bool] // drops some frames that the end sends
}

// newPipes makes the two ends of a D channel.
func newPipes() (*pipe, *pipe) {
	a, b := make(chan []byte, 256), make(chan []byte, 256)
	return &pipe{in: a, out: b, done: make(chan struct{})}, &pipe{in: b, out: a, done: make(chan struct{})}
}

func (p *pipe) ReadFrame(buf []byte) (int, error) {
	select {
	case b := <-p.in:
		return copy(buf, b), nil
	case <-p.done:
		return 0, ErrClosed
	}
}

func (p *pipe) WriteFrame(b []byte) error {
	if f := p.drop.Load(); f != nil && (*f)(b) {
		return nil
	}
	select {
	case p.out <- append([]byte(nil), b...):
	default:
	}
	return nil
}

func (p *pipe) Close() error { p.once.Do(func() { close(p.done) }); return nil }

// fast are the timers of the tests.
var fast = LinkConfig{Repeat: 5 * time.Millisecond, NL: 8, NT1: 50 * time.Millisecond}

func TestFrames(t *testing.T) {
	// The first octets of ND1301 section 3, figure 2a.
	for _, tc := range []struct {
		f    frame
		a    bool
		want byte
	}{
		{frame{typ: frameSABMR}, false, 0x0c},
		{frame{typ: frameSABMR}, true, 0x0e},
		{frame{typ: frameUA}, true, 0x0c},
		{frame{typ: frameUIC}, false, 0x44},
		{frame{typ: frameUIC}, true, 0x46},
		{frame{typ: frameUIR}, true, 0x44},
	} {
		tc.f.dlc = DLC{Channel: 17, Virtual: true}
		b := appendFrame(nil, tc.f, tc.a)
		if b[0] != tc.want || b[1] != 0x40|17<<1|1 {
			t.Errorf("%+v a=%v: % x", tc.f, tc.a, b)
		}
		got, err := parseFrame(b, !tc.a)
		if err != nil || got.typ != tc.f.typ || got.dlc != tc.f.dlc {
			t.Errorf("%+v: %+v %v", tc.f, got, err)
		}
	}
	ui := appendFrame(nil, frame{typ: frameUIC, dlc: DLC{Channel: 1}, n: 1, info: []byte{0x05}}, true)
	if want := []byte{0x46, 0x03, 0x13, 0x05}; string(ui) != string(want) {
		t.Errorf("UI(C): % x", ui)
	}
	for _, bad := range [][]byte{{0x46, 0x01, 0x03}, {0x47, 0x03, 0x03}, {0x0e, 0x03, 0xef, 0x00}, {0x46, 0x03, 0x05}, {0x0c, 0x03, 0xef}} {
		if _, err := parseFrame(bad, false); err == nil {
			t.Errorf("% x: no error", bad)
		}
	}
	if _, err := parseFrame(append([]byte{0x46, 0x03, 0x03}, make([]byte, 46)...), false); err == nil {
		t.Error("46 octets: no error")
	}
}

func TestMessages(t *testing.T) {
	m := Msg{Type: ISRMC, SIC: []byte{SICSpeechALaw}, Field: "*1#*50*5892#2001"}
	b := m.Append(nil)
	if b[0] != 0x00 || b[1] != 0x10 || string(b[2:]) != m.Field {
		t.Fatalf("% x", b)
	}
	got, err := ParseMsg(b)
	if err != nil || got.Type != ISRMC || string(got.SIC) != "\x10" || got.Field != m.Field {
		t.Fatalf("%+v %v", got, err)
	}
	crm, err := ParseMsg([]byte{0x08, 0x08})
	if err != nil || crm.Cause != CauseBY || crm.Cause.Q850() != 17 {
		t.Fatalf("CRM: %+v %v", crm, err)
	}
	// A data SIC of two octets: the extension bit is set in the first.
	if d, err := ParseMsg([]byte{0x00, 0xa0, 0x03, '1'}); err != nil || len(d.SIC) != 2 || d.Field != "1" {
		t.Errorf("data SIC: %+v %v", d, err)
	}
	for _, bad := range [][]byte{nil, {0x00}, {0x00, 0x80}, {0x08}} {
		if _, err := ParseMsg(bad); err == nil {
			t.Errorf("% x: no error", bad)
		}
	}
	strs, digits, err := ParseField("*1*2 3#*50*5892#*39F*1212#*100*Ann\x01B*1#7001")
	if err != nil || digits != "7001" || len(strs) != 4 {
		t.Fatalf("%+v %q %v", strs, digits, err)
	}
	if strs[0].Param(0) != "2 3" || strs[2].ID != "39F" || strs[2].Number() != "39" || DecodeText(strs[3].Param(0)) != "Ann*B" {
		t.Errorf("%+v", strs)
	}
	for _, bad := range []string{"*1", "*#", "*12AB#", "12*1#", "*a#"} {
		if _, _, err := ParseField(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if !(String{ID: "40B"}).MandatoryAtEnd() || (String{ID: "39F"}).MandatoryAtEnd() || (String{ID: "50"}).MandatoryAtEnd() {
		t.Error("suffixes")
	}
	if e := EncodeText("Zoë #1 £5 and a ✓ long name"); e != "Zoe \x021 $5 and a ? long n" || DecodeText(e) != "Zoe #1 £5 and a ? long n" {
		t.Errorf("text %q", e)
	}
	if CauseOf(16) != CauseCT || CauseOf(17) != CauseBY || CauseOf(31) != CauseCT || CauseOf(111) != CauseNT {
		t.Error("causes")
	}
}

func TestSelection(t *testing.T) {
	strs := []String{{ID: IDCLCOrd}, {ID: IDCLI, Params: []string{"5892"}}}
	if m := selection(0x10, strs, "2001"); len(m) != 1 || m[0].Type != ISRMC || m[0].Field != "*1#*50*5892#2001" {
		t.Fatalf("%+v", m)
	}
	strs = append(strs, String{ID: IDText, Params: []string{EncodeText("Alexandra Fitzgerald-Smythe"), TextName}})
	m := selection(0x10, strs, strings.Repeat("1234567890", 3))
	if len(m) != 3 || m[0].Type != ISRMI || m[1].Type != SSRMI || m[2].Type != SSRMC {
		t.Fatalf("%+v", m)
	}
	var sel string
	for _, x := range m {
		if n := len(x.Append(nil)); n > maxInfo {
			t.Errorf("%d octets", n)
		}
		sel += x.Field
	}
	got, digits, err := ParseField(sel)
	if err != nil || len(got) != 3 || digits != strings.Repeat("1234567890", 3) {
		t.Errorf("%+v %q %v", got, digits, err)
	}
}

// startLinks runs two links on a D channel.
func startLinks(t *testing.T, chans []int) (*Link, *Link, *pipe, *pipe) {
	t.Helper()
	pa, pb := newPipes()
	ca, cb := fast, fast
	ca.A, ca.Channels, cb.Channels = true, chans, chans
	a, b := NewLink(pa, ca), NewLink(pb, cb)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go a.Run(ctx)
	go b.Run(ctx)
	return a, b, pa, pb
}

// expect waits for a message indication.
func expect(t *testing.T, l *Link, d DLC, msg string) {
	t.Helper()
	select {
	case ind := <-l.Indications():
		if ind.Kind != Message || ind.DLC != d || string(ind.Msg) != msg {
			t.Fatalf("%+v, want %v %q", ind, d, msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no message %q", msg)
	}
}

func TestLink(t *testing.T) {
	a, b, pa, _ := startLinks(t, []int{1, 2})
	// The far end loses some UI(R) frames: the UI(C) comes again and
	// the receiver does not give it twice.
	var n int
	var mu sync.Mutex
	drop := func(f []byte) bool {
		mu.Lock()
		defer mu.Unlock()
		n++
		return f[0] == 0x44 && n%3 == 0 // UI(R) from PBX A
	}
	pa.drop.Store(&drop)
	for i := range 6 {
		msg := strings.Repeat("x", i+1)
		b.Send(DLC{Channel: 1}, []byte(msg))
		a.Send(DLC{Channel: 2, Virtual: true}, []byte(msg))
	}
	for i := range 6 {
		msg := strings.Repeat("x", i+1)
		expect(t, a, DLC{Channel: 1}, msg)
		expect(t, b, DLC{Channel: 2, Virtual: true}, msg)
	}
	if err := a.Send(DLC{Channel: 3}, []byte("x")); err == nil {
		t.Error("DLC 3: no error")
	}
	if err := a.Send(DLC{Channel: 1}, make([]byte, 46)); err == nil {
		t.Error("46 octets: no error")
	}
}

func TestLinkFailure(t *testing.T) {
	a, b, _, pb := startLinks(t, []int{1})
	b.Send(DLC{Channel: 1}, []byte("first"))
	expect(t, a, DLC{Channel: 1}, "first")
	// B hears nothing more: the UI(C) of A fails and A resets the DLC.
	all := func([]byte) bool { return true }
	pb.drop.Store(&all)
	a.Send(DLC{Channel: 1}, []byte("lost"))
	select {
	case ind := <-b.Indications():
		if ind.Kind != Message || string(ind.Msg) != "lost" {
			t.Fatalf("%+v", ind)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
	}
	select {
	case ind := <-a.Indications():
		if ind.Kind != Failure {
			t.Fatalf("%+v", ind)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no failure")
	}
	// B gets the SABMR of A: its DLC was in use.
	select {
	case ind := <-b.Indications():
		if ind.Kind != Reset {
			t.Fatalf("%+v", ind)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reset")
	}
}

// startSpans runs PBX A and PBX B on a D channel. The incoming calls go
// to the channels of the result.
func startSpans(t *testing.T, chans []int) (a, b *Span, inA, inB chan *Call) {
	t.Helper()
	pa, pb := newPipes()
	inA, inB = make(chan *Call, 4), make(chan *Call, 4)
	open := func(p *pipe) func() (Transport, error) { return func() (Transport, error) { return p, nil } }
	a = NewSpan(Config{A: true, Channels: chans, Open: open(pa), Link: fast}, func(c *Call) { inA <- c })
	b = NewSpan(Config{Channels: chans, Open: open(pb), Link: fast}, func(c *Call) { inB <- c })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go a.Run(ctx)
	go b.Run(ctx)
	// Let the start-up resets end: a late copy of a SABMR resets a DLC
	// that is in use.
	time.Sleep(200 * time.Millisecond)
	return a, b, inA, inB
}

// originate starts a call when the span has its link.
func originate(t *testing.T, s *Span, st Setup) *Call {
	t.Helper()
	for range 200 {
		c, err := s.Originate(st)
		if err == nil {
			return c
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no link")
	return nil
}

// event waits for the next event of a call.
func event(t *testing.T, c *Call, want EventKind) Event {
	t.Helper()
	select {
	case ev := <-c.Events():
		if ev.Kind != want {
			t.Fatalf("event %+v, want kind %d", ev, want)
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatalf("no event %d", want)
		return Event{}
	}
}

// accept waits for an incoming call.
func accept(t *testing.T, in chan *Call) *Call {
	t.Helper()
	select {
	case c := <-in:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("no incoming call")
		return nil
	}
}

func TestCall(t *testing.T) {
	a, _, _, inB := startSpans(t, []int{1, 2, 3})
	long := strings.Repeat("9", 40)
	out := originate(t, a, Setup{Called: long, Calling: "5892", Name: "Ann Smith", Diverted: "1212", Divert: DivertBusy})
	if out.Channel != 1 {
		t.Errorf("A took channel %d", out.Channel)
	}
	in := accept(t, inB)
	st := in.Setup
	if st.Called != long || st.Calling != "5892" || st.Name != "Ann Smith" || st.Diverted != "1212" || st.Divert != DivertBusy {
		t.Fatalf("%+v", st)
	}
	in.Alert()
	event(t, out, Ringing)
	in.Answer()
	event(t, out, Answered)
	in.Release(16)
	if ev := event(t, out, Released); ev.Cause != 16 {
		t.Errorf("cause %d", ev.Cause)
	}
	<-out.Done()
	// The channel is free again after the CIM.
	for range 100 {
		a.mu.Lock()
		free := a.busy[1] == nil
		a.mu.Unlock()
		if free {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if c := originate(t, a, Setup{Called: "2001"}); c.Channel != 1 {
		t.Errorf("channel %d", c.Channel)
	}
}

func TestBusyAndDivert(t *testing.T) {
	_, b, inA, _ := startSpans(t, []int{1, 2, 3})
	out := originate(t, b, Setup{Called: "2001", Calling: "300"})
	if out.Channel != 3 {
		t.Errorf("B took channel %d", out.Channel)
	}
	in := accept(t, inA)
	in.Release(17)
	if ev := event(t, out, Released); ev.Cause != 17 {
		t.Errorf("cause %d", ev.Cause)
	}
	// A diverts the next call with a NAM.
	out = originate(t, b, Setup{Called: "2002"})
	in = accept(t, inA)
	in.s.mu.Lock()
	in.state = stAlerted
	in.s.send(in.Channel, Msg{Type: NAM, Field: "*41B*4000#"})
	in.s.mu.Unlock()
	if ev := event(t, out, Diverted); ev.Target != "4000" || ev.Divert != DivertBusy {
		t.Errorf("%+v", ev)
	}
	out.Release(16)
	<-in.Done()
}

// bareSpan is a span with a link that does not run: the test reads
// the messages that the span sends.
func bareSpan(a bool, chans []int) (*Span, chan *Call) {
	in := make(chan *Call, 4)
	s := NewSpan(Config{A: a, Channels: chans, Link: fast}, func(c *Call) { in <- c })
	p, _ := newPipes()
	s.link = NewLink(p, s.cfg.Link)
	return s, in
}

// sent returns the next message that a bare span sent.
func sent(t *testing.T, s *Span) (DLC, Msg) {
	t.Helper()
	select {
	case r := <-s.link.out:
		m, err := ParseMsg(r.msg)
		if err != nil {
			t.Fatal(err)
		}
		return r.dlc, m
	case <-time.After(time.Second):
		t.Fatal("nothing sent")
		return DLC{}, Msg{}
	}
}

// deliver gives a message from the far end to a bare span.
func deliver(s *Span, d DLC, m Msg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handle(Indication{Kind: Message, DLC: d, Msg: m.Append(nil)})
}

func TestGlare(t *testing.T) {
	isrm := Msg{Type: ISRMC, SIC: []byte{SICSpeechALaw}, Field: "*1#2001"}
	// End Y (PBX B) gives up its call and takes the incoming one.
	b, inB := bareSpan(false, []int{1})
	out, _ := b.Originate(Setup{Called: "3001"})
	sent(t, b)
	deliver(b, DLC{Channel: 1}, isrm)
	event(t, out, Glare)
	if in := accept(t, inB); in.Setup.Called != "2001" || in.Channel != 1 {
		t.Errorf("%+v", in.Setup)
	}
	// End X (PBX A) keeps its call.
	a, inA := bareSpan(true, []int{1})
	out, _ = a.Originate(Setup{Called: "3001"})
	sent(t, a)
	deliver(a, DLC{Channel: 1}, isrm)
	select {
	case ev := <-out.Events():
		t.Errorf("event %+v", ev)
	case c := <-inA:
		t.Errorf("A took the call %+v", c.Setup)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRefusals(t *testing.T) {
	s, in := bareSpan(false, []int{1, 2, 3})
	// An unknown string that is mandatory at the end PBX.
	deliver(s, DLC{Channel: 1}, Msg{Type: ISRMC, SIC: []byte{SICSpeechALaw}, Field: "*999B#2001"})
	if d, m := sent(t, s); d.Channel != 1 || m.Type != CRM || m.Cause != CauseSNU || m.Field != "*94*999B#" {
		t.Errorf("%v %+v", d, m)
	}
	deliver(s, DLC{Channel: 1}, Msg{Type: CIM, Cause: CauseSNU})
	// A data call.
	deliver(s, DLC{Channel: 2}, Msg{Type: ISRMC, SIC: []byte{0x20}, Field: "2001"})
	if _, m := sent(t, s); m.Type != CRM || m.Cause != CauseSI {
		t.Errorf("%+v", m)
	}
	// A virtual call.
	deliver(s, DLC{Channel: 1, Virtual: true}, Msg{Type: ISRMC, SIC: []byte{SICSpeechALaw}, Field: "*10B#2001"})
	if d, m := sent(t, s); !d.Virtual || m.Type != CRM || m.Cause != CauseSU {
		t.Errorf("%v %+v", d, m)
	}
	// An unexpected message on an idle channel bars it.
	deliver(s, DLC{Channel: 3}, Msg{Type: CCM})
	if _, m := sent(t, s); m.Type != CRM || m.Cause != CauseMNU {
		t.Errorf("%+v", m)
	}
	// PBX B takes the last free channel: 3 is barred and 2 waits for
	// its CIM.
	if c, err := s.Originate(Setup{Called: "1"}); err != nil || c.Channel != 1 {
		t.Errorf("channel %v %v", c, err)
	}
	select {
	case c := <-in:
		t.Errorf("call %+v", c.Setup)
	default:
	}
}

func TestOverlap(t *testing.T) {
	s, in := bareSpan(false, []int{1})
	deliver(s, DLC{Channel: 1}, Msg{Type: ISRMI, SIC: []byte{SICSpeechALaw}, Field: "*1#*50*77#"})
	deliver(s, DLC{Channel: 1}, Msg{Type: SSRMI, Field: "*100*Bob*1#20"})
	deliver(s, DLC{Channel: 1}, Msg{Type: SSRMC, Field: "01"})
	c := accept(t, in)
	if c.Setup.Called != "2001" || c.Setup.Calling != "77" || c.Setup.Name != "Bob" {
		t.Errorf("%+v", c.Setup)
	}
	// Answer without ringing: NAM, then CCM.
	c.Answer()
	if _, m := sent(t, s); m.Type != NAM || m.Field != "*1#*50*2001#" {
		t.Errorf("%+v", m)
	}
	if _, m := sent(t, s); m.Type != CCM {
		t.Errorf("%+v", m)
	}
	// The far end clears: CIM with the same cause.
	deliver(s, DLC{Channel: 1}, Msg{Type: CRM, Cause: CauseCT})
	if _, m := sent(t, s); m.Type != CIM || m.Cause != CauseCT {
		t.Errorf("%+v", m)
	}
	<-c.Done()
}

func FuzzParse(f *testing.F) {
	f.Add([]byte{0x46, 0x03, 0x03, 0x00, 0x10, '*', '1', '#', '2'})
	f.Add([]byte{0x0e, 0x41, 0xef})
	f.Fuzz(func(t *testing.T, b []byte) {
		fr, err := parseFrame(b, false)
		if err != nil {
			return
		}
		if m, err := ParseMsg(fr.info); err == nil {
			ParseField(m.Field)
			if !bytes.Equal(m.Append(nil), maskParity(fr.info)) {
				t.Errorf("% x: round trip % x", fr.info, m.Append(nil))
			}
		}
	})
}

// maskParity clears bit 8 of the characters of a message, as ParseMsg
// does.
func maskParity(b []byte) []byte {
	m, _ := ParseMsg(b)
	n := len(b) - len(m.Field)
	out := append([]byte(nil), b...)
	for i := n; i < len(out); i++ {
		out[i] &= 0x7f
	}
	return out
}

// BenchmarkReceive measures the decoding of an ISRM: the frame, the
// message and the strings.
func BenchmarkReceive(b *testing.B) {
	isrm := Msg{Type: ISRMC, SIC: []byte{SICSpeechALaw}, Field: "*1#*50*5892#*100*Ann Smith*1#2001"}
	raw := appendFrame(nil, frame{typ: frameUIC, dlc: DLC{Channel: 5}, info: isrm.Append(nil)}, true)
	b.ReportAllocs()
	for b.Loop() {
		f, _ := parseFrame(raw, false)
		m, _ := ParseMsg(f.info)
		strs, digits, _ := ParseField(m.Field)
		readSetup(strs, digits)
	}
}

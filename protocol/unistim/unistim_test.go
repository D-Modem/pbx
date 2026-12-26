package unistim

import (
	"bytes"
	"net/netip"
	"testing"
	"time"
)

// TestHeader checks the header and the discovery packet.
func TestHeader(t *testing.T) {
	b := Header{Seq: 0x1234, Type: Ack, Dir: ToPhone}.Append(nil)
	if !bytes.Equal(b, []byte{0, 0, 0x12, 0x34, 1, 1}) {
		t.Fatalf("% x", b)
	}
	h, err := ParseHeader(b)
	if err != nil || h.Seq != 0x1234 || h.Type != Ack || h.Dir != ToPhone {
		t.Fatalf("%+v %v", h, err)
	}
	if _, err := ParseHeader([]byte{1, 0, 0, 0, 2, 2}); err == nil {
		t.Error("bad start")
	}
	if _, err := ParseHeader([]byte{0, 0}); err == nil {
		t.Error("short")
	}
	if !IsDiscovery(discovery) || IsDiscovery(discovery[:12]) {
		t.Error("discovery")
	}
}

// TestEvents checks the events of a phone.
func TestEvents(t *testing.T) {
	for _, c := range []struct {
		d    []byte
		want Event
	}{
		{[]byte{0xff, 0xff, 0xff, 0xff, 0x9e, 0x03, 0x08}, Event{Kind: Resume}},
		{[]byte{0xff, 0xff, 0xff, 0xff, 0x9a, 0x0d, 0x07, 0, 0, 0x00, 0x1b, 0xba, 0x01, 0x02, 0x03}, Event{Kind: MAC, MAC: "001bba010203"}},
		{[]byte{0, 0, 0, 0x13, 0x9a, 0x0a, 0x02, '0', '6', '0', '4', 'D', 'C', 'J', 0}, Event{Kind: Firmware, Firmware: "0604DCJ"}},
		{[]byte{0, 0, 0, 0x13, 0x9a, 0x04, 0x03, 0x03}, Event{Kind: Model, Model: ModelI2002}},
		{[]byte{0, 0, 0, 0x13, 0x99, 0x04, 0x00, 0x45}, Event{Kind: Key, Key: 0x45}},
		{[]byte{0, 0, 0, 0x13, 0x99, 0x03, 0x04}, Event{Kind: OffHook}},
		{[]byte{0, 0, 0, 0x13, 0x99, 0x03, 0x03}, Event{Kind: OnHook}},
		{[]byte{0, 0, 0, 0x13, 0x96, 0x03, 0x03}, Event{Kind: Other}},
		{[]byte{0xff, 0xff, 0xff, 0xff, 0x9a, 0x0d, 0x07, 0}, Event{Kind: Other}},
	} {
		if got := ParseEvent(c.d); got != c.want {
			t.Errorf("% x: %+v, want %+v", c.d, got, c.want)
		}
	}
	for k, want := range map[byte]byte{0x40: '0', 0x49: '9', KeyStar: '*', KeyHash: '#', KeyMute: 0} {
		if got := Digit(k); got != want {
			t.Errorf("Digit(%#x) = %q", k, got)
		}
	}
}

// TestCommands checks the sizes and the fields of the commands.
func TestCommands(t *testing.T) {
	// Each command has its length in its second byte.
	check := func(name string, d []byte) {
		t.Helper()
		for i := 0; i < len(d); {
			if d[i+1] < 2 || i+int(d[i+1]) > len(d) {
				t.Errorf("%s: bad length at %d: % x", name, i, d)
				return
			}
			i += int(d[i+1])
		}
	}
	check("text", Text(1, "Hello", true))
	check("title", Title("A long title text"))
	check("status", Status([4]string{"Redial", "Dial"}))
	check("fav", Fav(2, "201 Alice", IconOnHook))
	check("ring", Ring(3, 2))
	check("tone1", Tone(425, 0))
	check("tone2", Tone(350, 440))
	check("tone off", Tone(0, 0))
	check("close", CloseAudio())
	for i, d := range Init1(time.Now()) {
		check("init1 "+string(rune('0'+i)), d)
	}
	for i, d := range Init2(time.Now(), 8) {
		check("init2 "+string(rune('0'+i)), d)
	}
	dest := netip.MustParseAddrPort("192.168.1.5:20000")
	reqs := OpenAudio(8, 10000, dest)
	for _, d := range reqs {
		check("open", d)
	}
	call := reqs[2]
	if a, ok := AudioDest(call); !ok || a != dest {
		t.Errorf("AudioDest %v %v", a, ok)
	}
	if call[offCodec] != 8 || call[offPhoneRTP] != 0x27 || call[offPhoneRTP+1] != 0x10 {
		t.Errorf("open: % x", call)
	}
	if _, ok := AudioDest(Ping()); ok {
		t.Error("AudioDest of a ping")
	}
	if tx := Text(2, "x€y", false); tx[4] != 0x40 || tx[5] != 0x05 || string(tx[6:9]) != "x?y" || tx[29] != ' ' {
		t.Errorf("text % x", tx)
	}
	if s := Status([4]string{"Redial", "Dial"}); string(s[4:18]) != "Redial Dial   " {
		t.Errorf("status %q", s[4:])
	}
	if tn := Tone(350, 440); tn[4] != 0x0a || tn[5] != 0xf0 {
		t.Errorf("tone % x", tn)
	}
}

// pipe is a session whose packets go to a slice.
type pipe struct {
	s   *Session
	out [][]byte
}

// newPipe makes a session that records its packets.
func newPipe() *pipe {
	p := &pipe{}
	p.s = NewSession(func(b []byte) error { p.out = append(p.out, append([]byte(nil), b...)); return nil })
	return p
}

// pkt makes a packet from the phone.
func pkt(seq uint16, typ Type, data ...byte) []byte {
	return append(Header{Seq: seq, Type: typ, Dir: FromPhone}.Append(nil), data...)
}

// TestSession checks the sequence numbers, the acknowledgements and
// the retransmission.
func TestSession(t *testing.T) {
	p := newPipe()
	p.s.Send(Ping(), Arrow())
	if len(p.out) != 2 || p.out[0][3] != 1 || p.out[1][3] != 2 || p.s.Pending() != 2 {
		t.Fatalf("send: % x", p.out)
	}

	// The requests of the phone come in order, and each gets an ACK.
	p.out = nil
	if d, ok := p.s.Receive(pkt(0, Request, 1, 2)); !ok || !bytes.Equal(d, []byte{1, 2}) {
		t.Fatalf("request 0: %v % x", ok, d)
	}
	if _, ok := p.s.Receive(pkt(0, Request, 1, 2)); ok {
		t.Error("the same request twice")
	}
	if _, ok := p.s.Receive(pkt(5, Request)); ok {
		t.Error("a request after a lost one")
	}
	if len(p.out) != 2 || !bytes.Equal(p.out[0], []byte{0, 0, 0, 0, 1, 1}) {
		t.Errorf("acks: % x", p.out)
	}

	// An ACK of the second request acknowledges the first too.
	p.s.Receive(pkt(2, Ack))
	if p.s.Pending() != 0 {
		t.Errorf("pending %d", p.s.Pending())
	}
	p.s.Receive(pkt(9, Ack)) // a request that does not exist
	p.s.Send(Ping())
	if p.s.Pending() != 1 {
		t.Fatalf("pending %d", p.s.Pending())
	}

	// A resend request and the timer send the queue again.
	p.out = nil
	p.s.Receive(pkt(3, Resend))
	now := time.Now()
	if err := p.s.Tick(now); err != nil || len(p.out) != 1 {
		t.Fatalf("resend: %v %d", err, len(p.out))
	}
	var err error
	for i := 1; i <= MaxResends && err == nil; i++ {
		err = p.s.Tick(now.Add(time.Duration(i) * ResendTime))
	}
	if err != ErrLost {
		t.Errorf("lost: %v", err)
	}
	p.s.Reset()
	if p.s.Pending() != 0 {
		t.Error("reset")
	}
}

// TestSeqWrap checks the sequence numbers after 65535.
func TestSeqWrap(t *testing.T) {
	p := newPipe()
	p.s.out, p.s.acked, p.s.in = 0xfffe, 0xfffe, 0xffff
	p.s.Send(Ping(), Ping())
	p.s.Receive(pkt(0, Ack))
	if p.s.Pending() != 0 {
		t.Errorf("pending %d", p.s.Pending())
	}
	if _, ok := p.s.Receive(pkt(0xffff, Request)); !ok {
		t.Error("request 0xffff")
	}
	if _, ok := p.s.Receive(pkt(0, Request)); !ok {
		t.Error("request 0")
	}
}

// BenchmarkReceive measures the handling of a key event.
func BenchmarkReceive(b *testing.B) {
	s := NewSession(func([]byte) error { return nil })
	p := pkt(0, Request, 0, 0, 0, 0x13, 0x99, 0x04, 0x00, 0x45)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		p[2], p[3] = byte(i>>8), byte(i)
		d, _ := s.Receive(p)
		ParseEvent(d)
	}
}

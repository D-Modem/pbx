package t140

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// pipe is one direction of a packet link. drop tells which packets
// (counted from 0) the link loses.
type pipe struct {
	ch   chan []byte
	n    int
	drop func(n int) bool
}

// newPipe returns a link that loses the packets for which drop is true.
func newPipe(drop func(int) bool) *pipe { return &pipe{ch: make(chan []byte, 64), drop: drop} }

// WriteDatagram sends a copy of the packet, unless the link loses it.
func (p *pipe) WriteDatagram(_ context.Context, pkt []byte) error {
	n := p.n
	p.n++
	if p.drop != nil && p.drop(n) {
		return nil
	}
	p.ch <- append([]byte(nil), pkt...)
	return nil
}

// ReadDatagram gets the next packet.
func (p *pipe) ReadDatagram(ctx context.Context, buf []byte) (int, error) {
	select {
	case pkt := <-p.ch:
		return copy(buf, pkt), nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// readAll reads text until no text comes for 100 ms.
func readAll(t *testing.T, s *Stream) string {
	t.Helper()
	var b strings.Builder
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		text, err := s.ReadText(ctx)
		cancel()
		if err != nil {
			return b.String()
		}
		b.WriteString(text)
	}
}

// TestRoundTrip sends text with and without redundancy over a link
// with no loss.
func TestRoundTrip(t *testing.T) {
	for _, red := range []uint8{0, 100} {
		link := newPipe(nil)
		cfg := Config{PT: 98, RedPT: red, Interval: 5 * time.Millisecond}
		tx, rx := NewStream(link, cfg), NewStream(link, cfg)
		defer tx.Close()
		defer rx.Close()
		for _, part := range []string{"Hel", "lo\b", "\u2028Grüße"} {
			tx.WriteText(context.Background(), part)
			time.Sleep(8 * time.Millisecond)
		}
		if got, want := readAll(t, rx), "Hello\b\u2028Grüße"; got != want {
			t.Errorf("red %d: got %q, want %q", red, got, want)
		}
	}
}

// send makes packets of texts with a stream, with no timer: one packet
// for each text, then the packets that end the redundancy.
func send(cfg Config, texts ...string) [][]byte {
	s := &Stream{cfg: cfg, idle: true, start: time.Now(), ssrc: 7}
	var out [][]byte
	for _, t := range texts {
		s.pending = append(s.pending, t...)
		out = append(out, s.next())
	}
	for pkt := s.next(); pkt != nil; pkt = s.next() {
		out = append(out, pkt)
	}
	return out
}

// TestLoss checks the receiver on lost packets: the redundancy gets
// back up to two lost packets, and more loss shows U+FFFD.
func TestLoss(t *testing.T) {
	cfg := Config{PT: 98, RedPT: 100}
	texts := []string{"a", "b", "c", "d", "e", "f"}
	cases := []struct {
		name string
		lost []int
		want string
	}{
		{"none", nil, "abcdef"},
		{"one", []int{2}, "abcdef"},
		{"two", []int{2, 3}, "abcdef"},
		{"three", []int{1, 2, 3}, "a\ufffdcdef"},
		{"first", []int{0}, "abcdef"},
		{"last packets", []int{5, 6}, "abcdef"},
	}
	for _, c := range cases {
		pkts := send(cfg, texts...)
		var r receiver
		r.cfg = cfg
		var got strings.Builder
		for i, p := range pkts {
			if !contains(c.lost, i) {
				got.WriteString(r.take(p))
			}
		}
		if got.String() != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got.String(), c.want)
		}
	}
}

// contains tells if v has x.
func contains(v []int, x int) bool {
	for _, y := range v {
		if y == x {
			return true
		}
	}
	return false
}

// TestPlainLoss checks that a lost packet with no redundancy shows
// U+FFFD.
func TestPlainLoss(t *testing.T) {
	cfg := Config{PT: 98}
	pkts := send(cfg, "a", "b", "c")
	if len(pkts) != 3 {
		t.Fatalf("got %d packets, want 3: no redundancy packets", len(pkts))
	}
	var r receiver
	r.cfg = cfg
	got := r.take(pkts[0]) + r.take(pkts[2])
	if got != "a\ufffdc" {
		t.Errorf("got %q", got)
	}
}

// TestReceiverSkips checks that the receiver skips RTCP, other payload
// types, and old and double packets.
func TestReceiverSkips(t *testing.T) {
	cfg := Config{PT: 98, RedPT: 100}
	pkts := send(cfg, "x", "y")
	var r receiver
	r.cfg = cfg
	if got := r.take(pkts[0]); got != "x" {
		t.Fatalf("first: %q", got)
	}
	if got := r.take(pkts[0]); got != "" {
		t.Errorf("double: %q", got)
	}
	rtcp := []byte{0x80, 200, 0, 6, 0, 0, 0, 7}
	if got := r.take(rtcp); got != "" {
		t.Errorf("RTCP: %q", got)
	}
	other := (&rtp.Packet{PayloadType: 0, Seq: 999, Payload: []byte("zz")}).Append(nil)
	if got := r.take(other); got != "" {
		t.Errorf("audio: %q", got)
	}
	if got := r.take(pkts[1]); got != "y" {
		t.Errorf("second: %q", got)
	}
	bad := (&rtp.Packet{PayloadType: 100, Seq: 1000, SSRC: 7, Payload: []byte{0xe2, 0, 0}}).Append(nil)
	if got := r.take(bad); got != "" {
		t.Errorf("bad redundancy: %q", got)
	}
}

// TestRedHeader checks the bytes of a packet with redundancy against
// RFC 2198: the timestamp offset and the length of each block.
func TestRedHeader(t *testing.T) {
	s := &Stream{cfg: Config{PT: 98, RedPT: 100}, idle: true, start: time.Now(), ssrc: 1}
	s.gens[1] = gen{text: []byte("ab"), ts: 0}
	got := s.red([]byte("c"), 300)
	want := []byte{0x80 | 98, 0, 0, 0, 0x80 | 98, 300 >> 6, (300 & 0x3f) << 2, 2, 98, 'a', 'b', 'c'}
	if string(got) != string(want) {
		t.Errorf("got % x, want % x", got, want)
	}
}

// TestLongText checks that a long text goes in more packets, cut at
// the end of a character.
func TestLongText(t *testing.T) {
	cfg := Config{PT: 98, RedPT: 100}
	long := strings.Repeat("é", 700) // 1400 bytes
	pkts := send(cfg, long)
	var r receiver
	r.cfg = cfg
	var got strings.Builder
	for _, p := range pkts {
		got.WriteString(r.take(p))
	}
	if got.String() != long {
		t.Errorf("got %d bytes, want %d", got.Len(), len(long))
	}
	if strings.ContainsRune(got.String(), media.TextLost) {
		t.Error("a character is cut")
	}
}

// TestClose checks that a closed stream refuses text.
func TestClose(t *testing.T) {
	s := NewStream(newPipe(nil), Config{PT: 98})
	s.Close()
	s.Close()
	if err := s.WriteText(context.Background(), "x"); err != ErrClosed {
		t.Errorf("got %v", err)
	}
}

// BenchmarkPacket measures one packet with redundancy: the sender makes
// it and the receiver reads it.
func BenchmarkPacket(b *testing.B) {
	cfg := Config{PT: 98, RedPT: 100}
	s := &Stream{cfg: cfg, idle: true, start: time.Now(), ssrc: 1}
	var r receiver
	r.cfg = cfg
	text := []byte("hello there ")
	b.ReportAllocs()
	for b.Loop() {
		s.pending = append(s.pending, text...)
		if r.take(s.next()) == "" {
			b.Fatal("no text")
		}
	}
}

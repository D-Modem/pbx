package rtp

import (
	"bytes"
	"math"
	"testing"
	"time"
)

func TestPacketRoundTrip(t *testing.T) {
	in := Packet{Marker: true, PayloadType: 8, Seq: 65535, Timestamp: 1 << 31, SSRC: 0xdeadbeef, Payload: []byte{1, 2, 3}}
	var out Packet
	if err := out.Parse(in.Append(nil)); err != nil {
		t.Fatal(err)
	}
	if out.Marker != in.Marker || out.PayloadType != 8 || out.Seq != in.Seq || out.Timestamp != in.Timestamp || out.SSRC != in.SSRC || !bytes.Equal(out.Payload, in.Payload) {
		t.Fatalf("got %+v", out)
	}
}

func TestPacketCSRCExtensionPadding(t *testing.T) {
	b := []byte{
		0xb1, 0x00, 0, 1, 0, 0, 0, 2, 0, 0, 0, 3, // V=2 P=1 X=1 CC=1
		0, 0, 0, 9, // one CSRC
		0xbe, 0xde, 0, 1, 1, 2, 3, 4, // extension with one word
		0xaa, 0xbb, // payload
		0, 0, 3, // three bytes of padding
	}
	var p Packet
	if err := p.Parse(b); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.Payload, []byte{0xaa, 0xbb}) {
		t.Fatalf("payload = % x", p.Payload)
	}
	for _, bad := range [][]byte{nil, b[:11], {0x40, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, {0x8f, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}} {
		if err := p.Parse(bad); err == nil {
			t.Errorf("Parse(% x): no error", bad)
		}
	}
}

// feed sends packets of 160 samples every 20 ms to a new Stats.
//
//   - seqs: the sequence numbers in arrival order; the timestamp is
//     160 * the sequence number.
//   - delay: the extra network delay of the i-th arrival.
//   - clock: the sender's clock rate relative to ours (1 = equal).
func feed(seqs []uint16, delay func(i int) time.Duration, clock float64) Report {
	s := NewStats(8000)
	t0 := time.Unix(0, 0)
	for i, seq := range seqs {
		sendAt := time.Duration(float64(seq) * 20 * float64(time.Millisecond) / clock)
		s.Update(seq, uint32(seq)*160, t0.Add(sendAt+delay(i)))
	}
	return s.Report()
}

func noDelay(int) time.Duration { return 0 }

func TestLossReorderDuplicate(t *testing.T) {
	r := feed([]uint16{0, 1, 3, 2, 2, 5, 6}, noDelay, 1)
	want := Report{Received: 6, Expected: 7, Lost: 1, Reordered: 1, Duplicate: 1}
	if r.Received != want.Received || r.Expected != want.Expected || r.Lost != want.Lost || r.Reordered != want.Reordered || r.Duplicate != want.Duplicate {
		t.Fatalf("got %+v, want %+v", r, want)
	}
	if r.Jitter > time.Millisecond {
		t.Fatalf("jitter = %v on an even stream", r.Jitter)
	}
}

func TestSequenceWrap(t *testing.T) {
	var seqs []uint16
	for i := range 200 {
		seqs = append(seqs, uint16(65500+i))
	}
	r := feed(seqs, noDelay, 1)
	if r.Expected != 200 || r.Lost != 0 {
		t.Fatalf("got %+v", r)
	}
}

// TestJitter checks the RFC 3550 estimate on a stream whose delay
// changes by 4 ms on each packet. The estimate converges to 4 ms.
func TestJitter(t *testing.T) {
	seqs := make([]uint16, 500)
	for i := range seqs {
		seqs[i] = uint16(i)
	}
	r := feed(seqs, func(i int) time.Duration { return time.Duration(i%2) * 4 * time.Millisecond }, 1)
	if d := r.Jitter - 4*time.Millisecond; d < -100*time.Microsecond || d > 100*time.Microsecond {
		t.Fatalf("jitter = %v, want 4ms", r.Jitter)
	}
}

// TestDrift checks a sender whose clock is 100 ppm fast, for 10 minutes.
// 100 ppm over 600 s is 60 ms: 3 frames of 20 ms.
func TestDrift(t *testing.T) {
	seqs := make([]uint16, 30000)
	for i := range seqs {
		seqs[i] = uint16(i)
	}
	r := feed(seqs, noDelay, 1.0001)
	if math.Abs(r.DriftPPM-100) > 1 || r.Slips != 2 && r.Slips != 3 {
		t.Fatalf("drift = %.2f ppm, slips = %d; want 100 ppm, 3 slips", r.DriftPPM, r.Slips)
	}
}

func BenchmarkUpdate(b *testing.B) {
	s := NewStats(8000)
	t0 := time.Unix(0, 0)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		s.Update(uint16(i), uint32(i)*160, t0.Add(time.Duration(i)*20*time.Millisecond))
		i++
	}
}

func BenchmarkParse(b *testing.B) {
	buf := (&Packet{PayloadType: 0, Payload: make([]byte, 160)}).Append(nil)
	var p Packet
	b.ReportAllocs()
	for b.Loop() {
		p.Parse(buf)
	}
}

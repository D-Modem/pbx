package rtp

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// lo is the loopback address with a free port.
var lo = netip.MustParseAddrPort("127.0.0.1:0")

// pair opens two sessions that send to each other.
func pair(t testing.TB, latchB bool) (a, b *Session) {
	t.Helper()
	var err error
	if b, err = Listen(lo, SessionConfig{Format: media.G711a20, PT: 8, Latch: latchB}); err != nil {
		t.Fatal(err)
	}
	if a, err = Listen(lo, SessionConfig{Format: media.G711a20, PT: 8, Remote: b.LocalAddr()}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

func TestSessionBitExact(t *testing.T) {
	a, b := pair(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for i := range 50 {
		f := media.NewFrame(media.G711a20, 160)
		for j := range f.Payload {
			f.Payload[j] = byte(i + j)
		}
		f.Seq, f.Timestamp = uint16(i), uint32(i*160)
		if err := a.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := b.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for j, v := range got.Payload {
			if v != byte(i+j) {
				t.Fatalf("frame %d byte %d = %#x, want %#x", i, j, v, byte(i+j))
			}
		}
		got.Release()
	}
	if r := b.Report(); r.Received != 50 || r.Lost != 0 {
		t.Fatalf("report %+v, want 50 received and 0 lost", r)
	}

	// Symmetric RTP: b learned the address of a and can answer.
	f := media.NewFrame(media.G711a20, 160)
	if err := b.WriteFrame(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, err := a.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got.Release()
}

func TestSessionDropsOtherPayloadTypes(t *testing.T) {
	a, b := pair(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// A telephone-event packet, then a media packet.
	ev := Packet{PayloadType: 101, Seq: 1, SSRC: 1, Payload: []byte{1, 0, 0, 160}}
	a.conn.WriteToUDPAddrPort(ev.Append(nil), b.LocalAddr())
	f := media.NewFrame(media.G711a20, 160)
	f.Seq = 2
	a.WriteFrame(ctx, f)

	got, err := b.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Payload) != 160 {
		t.Fatalf("got %d bytes, want the 160-byte media frame", len(got.Payload))
	}
	got.Release()
}

func TestSessionReadStopsOnCancel(t *testing.T) {
	_, b := pair(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := b.ReadFrame(ctx); err == nil {
		t.Fatal("ReadFrame returned no error after the context ended")
	}
}

// TestSessionHoldAndMove checks that a held session sends nothing and
// that Move sends to the new address.
func TestSessionHoldAndMove(t *testing.T) {
	a, b := pair(t, false)
	c, err := Listen(lo, SessionConfig{Format: media.G711a20, PT: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	a.SetSending(false)
	a.WriteFrame(ctx, media.NewFrame(media.G711a20, 160))
	if f, err := b.ReadFrame(ctx); err == nil {
		f.Release()
		t.Fatal("a held session sent a frame")
	}

	a.SetSending(true)
	a.Move(c.LocalAddr())
	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.WriteFrame(ctx, media.NewFrame(media.G711a20, 160))
	f, err := c.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Release()
}

// BenchmarkSessionRoundTrip measures one write and one read on the
// loopback interface.
func BenchmarkSessionRoundTrip(bm *testing.B) {
	a, b := pair(bm, false)
	ctx := context.Background()
	bm.ReportAllocs()
	for i := 0; bm.Loop(); i++ {
		f := media.NewFrame(media.G711a20, 160)
		f.Seq = uint16(i)
		a.WriteFrame(ctx, f)
		got, err := b.ReadFrame(ctx)
		if err != nil {
			bm.Fatal(err)
		}
		got.Release()
	}
}

// TestSessionEvents checks that telephone events go through with the
// payload type of each side, and that a side with no telephone-event
// gets none.
func TestSessionEvents(t *testing.T) {
	b, err := Listen(lo, SessionConfig{Format: media.G711a20, PT: 8, EventPT: 101})
	if err != nil {
		t.Fatal(err)
	}
	c, err := Listen(lo, SessionConfig{Format: media.G711a20, PT: 8, EventPT: 96})
	if err != nil {
		t.Fatal(err)
	}
	x, err := Listen(lo, SessionConfig{Format: media.G711a20, PT: 8, EventPT: 96, Remote: c.LocalAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	a, err := Listen(lo, SessionConfig{Format: media.G711a20, PT: 8, EventPT: 101, Remote: b.LocalAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	defer b.Close()
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	e := media.Event{Code: 11, End: true, Duration: 800}
	f := media.NewFrame(media.G711a20, 0)
	f.Payload = e.Append(f.Payload)
	f.Event, f.Marker = true, true
	a.WriteFrame(ctx, f)
	got, err := b.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Event || !got.Marker {
		t.Fatalf("event %v marker %v, want both", got.Event, got.Marker)
	}
	x.WriteFrame(ctx, got) // a bridge: the leg to c uses PT 96
	got, err = c.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ev, _ := media.ParseEvent(got.Payload); !got.Event || ev != e {
		t.Fatalf("c got event %v %+v, want %+v", got.Event, ev, e)
	}
	got.Release()

	// A session with no telephone-event drops event frames.
	d, err := Listen(lo, SessionConfig{Format: media.G711a20, PT: 8, Remote: c.LocalAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	f = media.NewFrame(media.G711a20, 0)
	f.Payload, f.Event = e.Append(f.Payload), true
	d.WriteFrame(ctx, f)
	short, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	if got, err := c.ReadFrame(short); err == nil {
		got.Release()
		t.Fatal("a session with no telephone-event sent an event")
	}
}

// TestSessionComfortNoise checks comfort noise packets: received as CN
// frames, sent with the CN payload type, and dropped when comfort noise
// is off or not negotiated.
func TestSessionComfortNoise(t *testing.T) {
	b, err := Listen(lo, SessionConfig{Format: media.G711u20, PT: 0, CNPT: 13})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Listen(lo, SessionConfig{Format: media.G711u20, PT: 0, CNPT: 13, Remote: b.LocalAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	send := func(seq uint16, cn bool) {
		f := media.NewFrame(media.G711u20, 160)
		if cn {
			f.Payload = f.Payload[:1]
			f.Payload[0] = 60
		}
		f.Seq, f.CN = seq, cn
		if err := a.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	send(1, true)
	got, err := b.ReadFrame(ctx)
	if err != nil || !got.CN || len(got.Payload) != 1 || got.Payload[0] != 60 {
		t.Fatalf("CN frame: %+v, %v", got, err)
	}
	got.Release()

	// Off on the receiver (data mode): the CN packet is dropped and the
	// next audio comes.
	b.SetComfortNoise(false)
	send(2, true)
	send(3, false)
	got, err = b.ReadFrame(ctx)
	if err != nil || got.CN || len(got.Payload) != 160 {
		t.Fatalf("after off: %+v, %v", got, err)
	}
	got.Release()

	// Off on the sender: no CN packet goes out.
	b.SetComfortNoise(true)
	a.SetComfortNoise(false)
	send(4, true)
	send(5, false)
	got, err = b.ReadFrame(ctx)
	if err != nil || got.CN || len(got.Payload) != 160 {
		t.Fatalf("sender off: %+v, %v", got, err)
	}
	got.Release()
}

// TestTap checks that a tap gets the packets that a session sends and
// receives, and that nil removes it.
func TestTap(t *testing.T) {
	a, b := pair(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var sent, got int
	a.SetTap(func(out bool, local, remote netip.AddrPort, pkt []byte) {
		if out && remote == b.LocalAddr() && len(pkt) == 12+160 {
			sent++
		}
	})
	b.SetTap(func(out bool, local, remote netip.AddrPort, pkt []byte) {
		if !out && local == b.LocalAddr() {
			got++
		}
	})
	for i := range 3 {
		f := media.NewFrame(media.G711a20, 160)
		f.Seq, f.Timestamp = uint16(i), uint32(i*160)
		if i == 2 {
			a.SetTap(nil)
		}
		if err := a.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		r, err := b.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		r.Release()
	}
	if sent != 2 || got != 3 {
		t.Errorf("sent %d, got %d; want 2 and 3", sent, got)
	}
}

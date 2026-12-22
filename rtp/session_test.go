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

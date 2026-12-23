package rtp_test

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/srtp"
)

// TestSessionSRTP sends frames between two SRTP sessions and checks that
// a session with a cipher drops plain packets.
func TestSessionSRTP(t *testing.T) {
	ka, kb := srtp.NewKey(), srtp.NewKey()
	ca, _ := srtp.New(srtp.AESCM128SHA1_80, ka, kb)
	cb, _ := srtp.New(srtp.AESCM128SHA1_80, kb, ka)
	lo := netip.MustParseAddrPort("127.0.0.1:0")
	b, err := rtp.Listen(lo, rtp.SessionConfig{Format: media.G711u20, PT: 0, Cipher: cb, Latch: true})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a, err := rtp.Listen(lo, rtp.SessionConfig{Format: media.G711u20, PT: 0, Cipher: ca, Remote: b.LocalAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if !a.Secure() || !b.Secure() {
		t.Fatal("Secure is false")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// A plain session sends to b first: b must drop it and must not
	// latch to its address.
	plain, err := rtp.Listen(lo, rtp.SessionConfig{Format: media.G711u20, PT: 0, Remote: b.LocalAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	f := media.NewFrame(media.G711u20, 160)
	f.Payload[0] = 0xEE
	plain.WriteFrame(ctx, f)

	for i := range 10 {
		f := media.NewFrame(media.G711u20, 160)
		f.Payload[0], f.Seq, f.Timestamp = byte(i), uint16(i), uint32(i*160)
		if err := a.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := b.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got.Payload[0] != byte(i) {
			t.Fatalf("frame %d: payload %#x", i, got.Payload[0])
		}
		got.Release()
	}
	// b latched to a, not to the plain session.
	b.WriteFrame(ctx, media.NewFrame(media.G711u20, 160))
	got, err := a.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got.Release()
}

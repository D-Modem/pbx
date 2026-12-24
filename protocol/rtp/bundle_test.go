package rtp_test

import (
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/srtp"
)

// TestBundle sends audio, video and RTCP between two SRTP sessions on
// one socket each. The audio reader gets the audio only; the bundled
// stream gets the video and the RTCP, decrypted.
func TestBundle(t *testing.T) {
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
	va, vb := a.Bundle([]uint8{96}), b.Bundle([]uint8{96})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// The reader of the audio of b runs, as the conference does.
	frames := make(chan *media.Frame, 8)
	go func() {
		for {
			f, err := b.ReadFrame(ctx)
			if err != nil {
				return
			}
			frames <- f
		}
	}()

	video := make([]byte, 40)
	video[0], video[1] = 0x80, 96
	binary.BigEndian.PutUint16(video[2:], 7)
	binary.BigEndian.PutUint32(video[8:], 0xbbbb)
	video[39] = 0x55
	pli := make([]byte, 12)
	pli[0], pli[1] = 0x81, 206
	binary.BigEndian.PutUint16(pli[2:], 2)
	binary.BigEndian.PutUint32(pli[4:], 0xbbbb)
	if err := va.WriteDatagram(ctx, video); err != nil {
		t.Fatal(err)
	}
	if err := va.WriteDatagram(ctx, pli); err != nil {
		t.Fatal(err)
	}
	f := media.NewFrame(media.G711u20, 160)
	f.Payload[0] = 0x11
	a.WriteFrame(ctx, f)

	buf := make([]byte, media.MaxDatagram)
	for _, want := range [][]byte{video, pli} {
		n, err := vb.ReadDatagram(ctx, buf)
		if err != nil {
			t.Fatal(err)
		}
		if string(buf[:n]) != string(want) {
			t.Fatalf("bundled packet % x, want % x", buf[:n], want)
		}
	}
	select {
	case got := <-frames:
		if got.Payload[0] != 0x11 {
			t.Errorf("audio payload %#x", got.Payload[0])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no audio")
	}

	b.Close()
	if _, err := vb.ReadDatagram(ctx, buf); err != media.ErrClosed {
		t.Errorf("read after close: %v", err)
	}
}

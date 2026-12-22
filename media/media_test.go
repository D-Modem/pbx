package media

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestRelayBitExact sends every byte value through a data-mode relay
// and checks that the payload does not change.
func TestRelayBitExact(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	src, dst := NewPipe(G711u20, 4), NewPipe(G711u20, 4)
	go Relay(ctx, ModeData, src, dst)

	for seq := range 2 {
		f := NewFrame(G711u20, 160)
		f.Seq = uint16(seq)
		for i := range f.Payload {
			f.Payload[i] = byte(seq*160 + i)
		}
		if err := src.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := dst.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for i, b := range got.Payload {
			if b != byte(seq*160+i) {
				t.Fatalf("frame %d byte %d = %#x, want %#x", seq, i, b, byte(seq*160+i))
			}
		}
		got.Release()
	}
}

// TestRelayDataModeNoTranscode checks that data mode refuses two
// G.711 laws, and that voice mode does not.
func TestRelayDataModeNoTranscode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	u, a := NewPipe(G711u20, 1), NewPipe(G711a20, 1)
	if err := Relay(ctx, ModeData, u, a); !errors.Is(err, ErrFormatMismatch) {
		t.Fatalf("data mode: err = %v, want ErrFormatMismatch", err)
	}
	cancel()
	if err := Relay(ctx, ModeVoice, u, a); !errors.Is(err, context.Canceled) {
		t.Fatalf("voice mode: err = %v, want context.Canceled", err)
	}
}

// TestPipeClose checks that a closed pipe reports ErrClosed.
func TestPipeClose(t *testing.T) {
	p := NewPipe(G711u20, 0)
	p.Close()
	ctx := context.Background()
	if _, err := p.ReadFrame(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("ReadFrame: %v", err)
	}
	if err := p.WriteFrame(ctx, NewFrame(G711u20, 160)); !errors.Is(err, ErrClosed) {
		t.Fatalf("WriteFrame: %v", err)
	}
}

func TestSamples(t *testing.T) {
	if n := G711u20.Samples(); n != 160 {
		t.Fatalf("Samples = %d, want 160", n)
	}
}

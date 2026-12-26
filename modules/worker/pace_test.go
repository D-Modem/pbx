package worker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// heldPipe is a pipe whose far end can hold the call.
type heldPipe struct {
	*media.Pipe
	held atomic.Bool
}

func (p *heldPipe) Held() bool { return p.held.Load() }

// audioFrame returns a mu-law frame with the numbers seq and ts.
func audioFrame(seq uint16, ts uint32) *media.Frame {
	f := media.NewFrame(media.G711u20, 160)
	for i := range f.Payload {
		f.Payload[i] = 0x12
	}
	f.Seq, f.Timestamp = seq, ts
	return f
}

// isSilence tells if a frame is one packet time of mu-law silence.
func isSilence(f *media.Frame) bool {
	if len(f.Payload) != 160 {
		return false
	}
	for _, b := range f.Payload {
		if b != silenceU {
			return false
		}
	}
	return true
}

// TestPacerGap checks that the pacer passes audio, then sends silence
// after paceGap with no frame, with the numbers of the audio continued,
// and then stops the silence when audio comes again.
func TestPacerGap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pipe := media.NewPipe(media.G711u20, 8)
	p := newPacer(ctx, pipe)

	pipe.WriteFrame(ctx, audioFrame(100, 16000))
	f, err := p.ReadFrame(ctx)
	if err != nil || f.Seq != 100 || isSilence(f) {
		t.Fatalf("first frame: %+v, %v", f, err)
	}
	f.Release()

	start := time.Now()
	f, err = p.ReadFrame(ctx)
	if err != nil || !isSilence(f) {
		t.Fatalf("gap frame: %+v, %v", f, err)
	}
	if d := time.Since(start); d < paceGap-20*time.Millisecond {
		t.Errorf("silence after %v, want about %v", d, paceGap)
	}
	if f.Seq != 101 || f.Timestamp != 16160 {
		t.Errorf("silence numbers: seq %d ts %d, want 101 16160", f.Seq, f.Timestamp)
	}
	f.Release()

	// While filling, a frame comes each packet time, not in a burst.
	start = time.Now()
	for range 5 {
		f, _ = p.ReadFrame(ctx)
		f.Release()
	}
	if d := time.Since(start); d < 80*time.Millisecond || d > 200*time.Millisecond {
		t.Errorf("5 silence frames took %v, want about 100 ms", d)
	}

	pipe.WriteFrame(ctx, audioFrame(200, 32000))
	f, _ = p.ReadFrame(ctx)
	if isSilence(f) || f.Seq != 200 {
		t.Errorf("after the gap: %+v", f)
	}
	f.Release()
}

// TestPacerHold checks that a held call gets silence after one packet
// time, and that onHold tells the changes of the hold state.
func TestPacerHold(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pipe := &heldPipe{Pipe: media.NewPipe(media.G711u20, 8)}
	p := newPacer(ctx, pipe)
	var changes []bool
	p.onHold = func(on bool) { changes = append(changes, on) }

	pipe.held.Store(true)
	start := time.Now()
	for range 3 {
		f, err := p.ReadFrame(ctx)
		if err != nil || !isSilence(f) {
			t.Fatalf("held frame: %+v, %v", f, err)
		}
		f.Release()
	}
	if d := time.Since(start); d > paceGap {
		t.Errorf("3 held frames took %v, want about 60 ms", d)
	}

	pipe.held.Store(false)
	pipe.WriteFrame(ctx, audioFrame(7, 700))
	f, _ := p.ReadFrame(ctx)
	if isSilence(f) {
		t.Error("audio after the hold is silence")
	}
	f.Release()
	if len(changes) != 2 || !changes[0] || changes[1] {
		t.Errorf("hold changes %v, want [true false]", changes)
	}
}

// TestPacerCodecs checks that only G.711 calls get a pacer, with the
// silence code of their law.
func TestPacerCodecs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if p := newPacer(ctx, media.NewPipe(media.G711a20, 1)); p == nil || p.silent != silenceA {
		t.Errorf("A-law pacer: %+v", p)
	}
	clear := media.Format{Codec: media.CodecClearmode, Rate: 8000, Ptime: 20 * time.Millisecond}
	if p := newPacer(ctx, media.NewPipe(clear, 1)); p != nil {
		t.Error("a CLEARMODE call got a pacer")
	}
}

// BenchmarkPacer measures the cost of the pacer for each frame of a
// call that sends audio, against a direct read of the pipe.
func BenchmarkPacer(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, paced := range []bool{false, true} {
		name := "direct"
		if paced {
			name = "paced"
		}
		b.Run(name, func(b *testing.B) {
			pipe := media.NewPipe(media.G711u20, 64)
			var src media.Endpoint = pipe
			if paced {
				src = pacedEndpoint{pipe, newPacer(ctx, pipe)}
			}
			go func() {
				for i := 0; ctx.Err() == nil; i++ {
					if pipe.WriteFrame(ctx, audioFrame(uint16(i), uint32(i*160))) != nil {
						return
					}
				}
			}()
			b.ReportAllocs()
			for b.Loop() {
				f, err := src.ReadFrame(ctx)
				if err != nil {
					b.Fatal(err)
				}
				f.Release()
			}
		})
	}
}

package dtmf

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// TestTap checks that Tap gets the audio frames and not the events.
func TestTap(t *testing.T) {
	p := media.NewPipe(media.G711u20, 8)
	r := NewReader(context.Background(), p)
	defer r.Stop()
	var n atomic.Int32
	r.Tap(func(f *media.Frame) { n.Add(int32(len(f.Payload))) })
	p.WriteFrame(context.Background(), media.NewFrame(media.G711u20, 160))
	ev := media.NewFrame(media.G711u20, 0)
	ev.Event = true
	ev.Payload = media.Event{Code: 5, End: true}.Append(ev.Payload)
	p.WriteFrame(context.Background(), ev)
	k, err := r.Next(context.Background(), time.Second)
	if err != nil || k != '5' || n.Load() != 160 {
		t.Fatalf("key %q %v, %d samples", k, err, n.Load())
	}
	r.Tap(nil)
	p.WriteFrame(context.Background(), media.NewFrame(media.G711u20, 160))
	time.Sleep(20 * time.Millisecond)
	if n.Load() != 160 {
		t.Fatal("the tap got a frame after Tap(nil)")
	}
}

package dtmf

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// TestSend sends keys and reads them back with a Reader, and checks the
// packets of one key.
func TestSend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p := media.NewPipe(media.G711u20, 100)
	r := NewReader(ctx, p)
	start := time.Now()
	if err := Send(ctx, p, "*1,#"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Errorf("Send took %v: not in real time", d)
	}
	got, err := r.Collect(ctx, 5, 0, time.Second, 200*time.Millisecond)
	if err != nil || got != "*1#" {
		t.Fatalf("%q, %v", got, err)
	}
	if err := Send(ctx, p, "x"); err == nil {
		t.Error("no error for a bad key")
	}
}

// TestSendPackets checks the packets of one key: one timestamp, a
// marker on the first, growing durations, and three end packets.
func TestSendPackets(t *testing.T) {
	ctx := context.Background()
	p := media.NewPipe(media.G711u20, 100)
	if err := Send(ctx, p, "5"); err != nil {
		t.Fatal(err)
	}
	var ts uint32
	for n := range sendLength + sendEnds {
		f, err := p.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		e, err := media.ParseEvent(f.Payload)
		if err != nil || e.Digit() != '5' || f.Marker != (n == 0) || e.End != (n >= sendLength) || int(e.Duration) != 160*min(n+1, sendLength) || f.Seq != uint16(n) {
			t.Errorf("packet %d: %+v %+v %v", n, f, e, err)
		}
		if n == 0 {
			ts = f.Timestamp
		} else if f.Timestamp != ts {
			t.Errorf("packet %d: timestamp %d, want %d", n, f.Timestamp, ts)
		}
		f.Release()
	}
}

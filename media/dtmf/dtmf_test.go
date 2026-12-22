package dtmf

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// press writes the packets of one key as a phone sends them: two
// packets, then the end packet three times, all with one timestamp.
func press(t *testing.T, p *media.Pipe, key byte, ts uint32) {
	t.Helper()
	code, ok := media.EventCode(key)
	if !ok {
		t.Fatalf("no event for %q", key)
	}
	for i, end := range []bool{false, false, true, true, true} {
		f := media.NewFrame(media.G711u20, 0)
		f.Event, f.Timestamp, f.Marker = true, ts, i == 0
		f.Payload = media.Event{Code: code, End: end, Volume: 10, Duration: uint16(160 * (i + 1))}.Append(f.Payload)
		p.WriteFrame(context.Background(), f)
	}
	// An audio frame between keys is dropped.
	p.WriteFrame(context.Background(), media.NewFrame(media.G711u20, 160))
}

func TestCollect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := media.NewPipe(media.G711u20, 100)
	r := NewReader(ctx, p)
	for i, k := range []byte("201#") {
		press(t, p, k, uint32(1000*i))
	}
	got, err := r.Collect(ctx, 10, '#', time.Second, time.Second)
	if err != nil || got != "201" {
		t.Fatalf("%q, %v, want 201", got, err)
	}
	// A timeout after keys ends the entry; a timeout before is an error.
	press(t, p, '7', 9000)
	if got, err := r.Collect(ctx, 10, '#', time.Second, 50*time.Millisecond); err != nil || got != "7" {
		t.Errorf("%q, %v, want 7", got, err)
	}
	if _, err := r.Collect(ctx, 10, '#', 50*time.Millisecond, time.Second); !errors.Is(err, ErrTimeout) {
		t.Errorf("err %v, want ErrTimeout", err)
	}
	press(t, p, '1', 10000)
	press(t, p, '2', 11000)
	if got, _ := r.Collect(ctx, 1, '#', time.Second, time.Second); got != "1" {
		t.Errorf("max 1: %q", got)
	}
	time.Sleep(20 * time.Millisecond)
	r.Flush()
	if _, err := r.Next(ctx, 20*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Errorf("a key after Flush: %v", err)
	}
	r.Stop()
	r2 := NewReader(ctx, p)
	p.Close()
	if _, err := r2.Next(ctx, time.Second); err == nil || errors.Is(err, ErrTimeout) {
		t.Errorf("closed endpoint: %v", err)
	}
	if _, err := r.Next(ctx, time.Second); err == nil || errors.Is(err, ErrTimeout) {
		t.Errorf("closed endpoint: %v", err)
	}
}

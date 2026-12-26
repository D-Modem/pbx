package r2

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/dahdi"
	"github.com/D-Modem/pbx/protocol/r2"
)

// fakeSlot is one end of a timeslot between two spans in memory. Its
// reads come each 20 ms, like a DAHDI channel.
type fakeSlot struct {
	peer   *fakeSlot
	mu     sync.Mutex
	tx     byte
	events chan dahdi.Event
	in     chan *media.Frame
	tick   *time.Ticker
}

// slotPair makes the two ends of a timeslot.
func slotPair() (*fakeSlot, *fakeSlot) {
	mk := func() *fakeSlot {
		return &fakeSlot{tx: 0b1001, events: make(chan dahdi.Event, 16), in: make(chan *media.Frame, 50), tick: time.NewTicker(20 * time.Millisecond)}
	}
	a, b := mk(), mk()
	a.peer, b.peer = b, a
	return a, b
}

func (f *fakeSlot) Format() media.Format { return media.G711a20 }

// ReadFrame gives the next frame of the peer, or silence, each 20 ms.
func (f *fakeSlot) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case <-f.tick.C:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case fr := <-f.in:
		return fr, nil
	default:
	}
	fr := media.NewFrame(media.G711a20, 160)
	for i := range fr.Payload {
		fr.Payload[i] = 0xd5
	}
	return fr, nil
}

// WriteFrame gives a frame to the peer.
func (f *fakeSlot) WriteFrame(_ context.Context, fr *media.Frame) error {
	select {
	case f.peer.in <- fr:
	default:
		fr.Release()
	}
	return nil
}

// SetBits sets the sent bits and tells the peer.
func (f *fakeSlot) SetBits(abcd byte) error {
	f.mu.Lock()
	f.tx = abcd
	f.mu.Unlock()
	select {
	case f.peer.events <- dahdi.Event{Kind: dahdi.EventBits}:
	default:
	}
	return nil
}

// Bits returns the bits of the peer.
func (f *fakeSlot) Bits() (byte, error) {
	f.peer.mu.Lock()
	defer f.peer.mu.Unlock()
	return f.peer.tx, nil
}

func (f *fakeSlot) Events() <-chan dahdi.Event { return f.events }
func (f *fakeSlot) Close() error               { return nil }

// router answers the calls of span b as the test says.
type router struct {
	calls chan routed
	do    func(ctx context.Context, call module.Call) error
}

// routed is one routed call.
type routed struct {
	dest   string
	caller string
}

// Route records the call and runs do.
func (r *router) Route(ctx context.Context, call module.Call, dest string) error {
	r.calls <- routed{dest: dest, caller: call.Caller().User}
	return r.do(ctx, call)
}

// setup makes a channel with spans a and b, joined by two timeslots,
// and starts it.
//
//   - variant: the variant of the two spans.
//   - maxDNIS: the max_dnis of span b.
//   - do: what the router of span b does with a call.
func setup(t *testing.T, variant string, maxDNIS int, do func(ctx context.Context, call module.Call) error) (*Channel, *router) {
	t.Helper()
	pairs := map[int][2]*fakeSlot{}
	for _, n := range []int{1, 2} {
		a, b := slotPair()
		pairs[n] = [2]*fakeSlot{a, b}
	}
	open := func(name string) opener {
		side := 0
		if name == "b" {
			side = 1
		}
		return func(ts int) (slot, error) { return pairs[ts][side], nil }
	}
	cfg := Config{Spans: []SpanConfig{
		{Name: "a", Channel: 1, Timeslots: "1-2", Variant: variant},
		{Name: "b", Channel: 32, Timeslots: "1-2", Variant: variant, MaxDNIS: maxDNIS, Context: "trunk"},
	}}
	c, err := newChannel(cfg, slog.New(slog.DiscardHandler), open)
	if err != nil {
		t.Fatal(err)
	}
	c.timers = r2.Timers{Digit: 400 * time.Millisecond, Step: 3 * time.Second}
	r := &router{calls: make(chan routed, 4), do: do}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go c.Receive(ctx, r)
	// Wait until the timeslots are open.
	for _, s := range c.spans {
		for _, ts := range s.slots {
			for range 100 {
				ts.mu.Lock()
				open := ts.dev != nil
				ts.mu.Unlock()
				if open {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
	time.Sleep(50 * time.Millisecond)
	return c, r
}

// dial calls a number on span a.
func dial(t *testing.T, c *Channel, target string) (module.Leg, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return c.Dial(ctx, target, module.DialOptions{From: "+4321"})
}

// idle waits until all timeslots are idle.
func idle(t *testing.T, c *Channel) {
	t.Helper()
	for range 200 {
		busy := false
		for _, s := range c.spans {
			for _, ts := range s.slots {
				ts.mu.Lock()
				busy = busy || ts.state != stateIdle
				ts.mu.Unlock()
			}
		}
		if !busy {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("a timeslot is not idle")
}

// TestCall makes a call from span a to span b, answers it, and hangs up
// on span a.
func TestCall(t *testing.T) {
	t.Parallel()
	ended := make(chan struct{})
	c, r := setup(t, "ITU", 7, func(ctx context.Context, call module.Call) error {
		call.Ring(ctx)
		call.Answer(ctx)
		<-ctx.Done()
		close(ended)
		return ctx.Err()
	})
	l, err := dial(t, c, "r2:5551234@a")
	if err != nil {
		t.Fatal(err)
	}
	got := <-r.calls
	if got.dest != "5551234" || got.caller != "4321" {
		t.Errorf("routed %+v", got)
	}
	// Audio goes through the timeslot after the register phase.
	f := media.NewFrame(media.G711a20, 160)
	f.Payload[0] = 0x42
	l.Media().WriteFrame(context.Background(), f)
	l.Hangup(context.Background(), 16)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("span b did not see the clear forward")
	}
	idle(t, c)
}

// TestBusy refuses a call on span b.
func TestBusy(t *testing.T) {
	t.Parallel()
	c, _ := setup(t, "BR", 4, func(context.Context, module.Call) error {
		return &module.DialError{Cause: 17}
	})
	_, err := dial(t, c, "r2:1234")
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 17 {
		t.Fatalf("got %v", err)
	}
	idle(t, c)
}

// TestFarClear answers on span b and hangs up there; the leg of span a
// ends.
func TestFarClear(t *testing.T) {
	t.Parallel()
	c, r := setup(t, "MX", 0, func(ctx context.Context, call module.Call) error {
		call.Answer(ctx)
		time.Sleep(100 * time.Millisecond)
		return nil
	})
	l, err := dial(t, c, "r2:77@a")
	if err != nil {
		t.Fatal(err)
	}
	if got := <-r.calls; got.dest != "77" {
		t.Errorf("routed %+v", got)
	}
	select {
	case <-l.(*outLeg).Ended():
	case <-time.After(5 * time.Second):
		t.Fatal("the leg did not end")
	}
	l.Hangup(context.Background(), 16)
	idle(t, c)
}

// TestDialErrors checks the targets that the channel refuses.
func TestDialErrors(t *testing.T) {
	c, err := newChannel(Config{Spans: []SpanConfig{{Name: "a", Channel: 1}}}, nil, func(string) opener {
		return func(int) (slot, error) { return nil, errors.New("closed") }
	})
	if err != nil {
		t.Fatal(err)
	}
	for target, cause := range map[string]int{"r2:12a": 28, "r2:12@x": 3, "r2:12": 34} {
		_, err := c.Dial(context.Background(), target, module.DialOptions{})
		var de *module.DialError
		if !errors.As(err, &de) || de.Cause != cause {
			t.Errorf("%s: got %v", target, err)
		}
	}
}

// TestConfig checks the errors of the configuration.
func TestConfig(t *testing.T) {
	for _, sc := range []SpanConfig{
		{Channel: 1},
		{Name: "a"},
		{Name: "a", Channel: 1, Variant: "XX"},
		{Name: "a", Channel: 1, Law: "pcm"},
		{Name: "a", Channel: 1, Timeslots: "0-3"},
		{Name: "a", Channel: 1, MaxDNIS: -1},
	} {
		if _, err := New(Config{Spans: []SpanConfig{sc}}, nil); err == nil {
			t.Errorf("no error for %+v", sc)
		}
	}
	if _, err := New(Config{Spans: []SpanConfig{{Name: "a", Channel: 1}, {Name: "a", Channel: 33}}}, nil); err == nil {
		t.Error("no error for a span name twice")
	}
	c, err := New(Config{Spans: []SpanConfig{{Name: "a", Channel: 1, MaxANI: -1}}}, nil)
	if err != nil || len(c.spans[0].slots) != 30 || c.spans[0].maxANI != 0 || c.spans[0].context != "incoming" {
		t.Fatalf("%v %+v", err, c)
	}
}

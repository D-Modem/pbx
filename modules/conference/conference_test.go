package conference

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module/moduletest"
)

// newApp makes an app with a configuration, as Provision does.
func newApp(cfg Config) *App {
	return &App{cfg: cfg, rooms: map[string]*room{}, state: map[string]ownerState{}}
}

// press sends one key as RFC 4733 end packets.
func press(c *moduletest.MediaCall, key byte) {
	code, _ := media.EventCode(key)
	f := media.NewFrame(media.G711u20, 0)
	f.Event, f.Timestamp = true, uint32(time.Now().UnixNano())
	f.Payload = media.Event{Code: code, End: true}.Append(f.Payload)
	c.M.In.WriteFrame(context.Background(), f)
}

// speak sends a 1 kHz tone from the caller in real time until ctx ends.
func speak(ctx context.Context, c *moduletest.MediaCall) {
	src := tone.Tone{Freqs: []float64{1000}, Level: -10}.Source()
	buf := make([]int16, frameSamples)
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		src.Read(buf)
		f := media.NewFrame(media.G711u20, frameSamples)
		for i, s := range buf {
			f.Payload[i] = g711.EncodeULaw(s)
		}
		if c.M.In.WriteFrame(ctx, f) != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// level returns the RMS of the frames that a caller hears in d.
func level(t *testing.T, c *moduletest.MediaCall, d time.Duration) float64 {
	t.Helper()
	// Drop what the caller heard before now.
	for {
		select {
		case f := <-drainOne(c):
			f.Release()
			continue
		default:
		}
		break
	}
	var sum float64
	n := 0
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		f, err := c.M.Out.ReadFrame(ctx)
		cancel()
		if err != nil {
			t.Fatalf("no audio: %v", err)
		}
		for _, b := range f.Payload {
			s := float64(g711.DecodeULaw(b))
			sum += s * s
			n++
		}
		f.Release()
	}
	return math.Sqrt(sum / float64(n))
}

// drainOne returns a channel with one frame of the caller, or no frame
// if none waits.
func drainOne(c *moduletest.MediaCall) <-chan *media.Frame {
	ch := make(chan *media.Frame, 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if f, err := c.M.Out.ReadFrame(ctx); err == nil {
		ch <- f
	}
	return ch
}

// start runs a call in the room and returns the call and its result.
func start(ctx context.Context, a *App, room string) (*moduletest.MediaCall, <-chan error) {
	c := moduletest.NewMediaCall()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, c, []string{room}) }()
	return c, done
}

// waitMembers waits until the room has n members.
func waitMembers(t *testing.T, a *App, name string, n int) {
	t.Helper()
	for range 200 {
		for _, r := range a.Rooms() {
			if r.Name == name && r.Members == n {
				return
			}
		}
		if n == 0 && len(a.Rooms()) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("room %q has no %d members: %v", name, n, a.Rooms())
}

// TestMix makes sure that each member hears the others and not itself,
// and that "*" mutes a member.
func TestMix(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp(Config{Rooms: map[string]RoomConfig{"r": {Quiet: true}}})
	ca, _ := start(ctx, a, "r")
	cb, _ := start(ctx, a, "r")
	cc, _ := start(ctx, a, "r")
	waitMembers(t, a, "r", 3)
	go speak(ctx, ca)
	time.Sleep(100 * time.Millisecond)

	if l := level(t, cb, 300*time.Millisecond); l < 1000 {
		t.Errorf("B hears level %.0f, want the tone of A", l)
	}
	if l := level(t, cc, 300*time.Millisecond); l < 1000 {
		t.Errorf("C hears level %.0f, want the tone of A", l)
	}
	if l := level(t, ca, 300*time.Millisecond); l > 50 {
		t.Errorf("A hears level %.0f, want silence", l)
	}

	press(ca, '*')
	time.Sleep(100 * time.Millisecond)
	if l := level(t, cb, 300*time.Millisecond); l > 50 {
		t.Errorf("B hears level %.0f after A muted, want silence", l)
	}
	press(ca, '*')
	time.Sleep(300 * time.Millisecond) // the unmute beep plays to A only
	if l := level(t, cb, 300*time.Millisecond); l < 1000 {
		t.Errorf("B hears level %.0f after A unmuted, want the tone of A", l)
	}
}

// TestLeave makes sure that "#" ends the call and that the room closes
// when the last member leaves.
func TestLeave(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp(Config{Open: true})
	c, done := start(ctx, a, "any")
	waitMembers(t, a, "any", 1)
	go func() { // drain
		for {
			f, err := c.M.Out.ReadFrame(ctx)
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	press(c, '#')
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("# does not end the call")
	}
	if c.Cause != 16 {
		t.Errorf("cause %d, want 16", c.Cause)
	}
	waitMembers(t, a, "any", 0)
}

// TestRefused makes sure that an unknown room, a full room and a wrong
// PIN refuse the caller.
func TestRefused(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp(Config{Rooms: map[string]RoomConfig{"one": {Max: 1, Quiet: true}, "pin": {PIN: "42"}}})

	c := moduletest.NewMediaCall()
	if err := a.Run(ctx, c, []string{"nope"}); !errors.Is(err, errUnknown) || c.Cause != causeRejected {
		t.Errorf("unknown room: %v, cause %d", err, c.Cause)
	}

	start(ctx, a, "one")
	waitMembers(t, a, "one", 1)
	c = moduletest.NewMediaCall()
	if err := a.Run(ctx, c, []string{"one"}); !errors.Is(err, errFull) || c.Cause != causeBusy {
		t.Errorf("full room: %v, cause %d", err, c.Cause)
	}

	c, done := start(ctx, a, "pin")
	for range pinTries {
		time.Sleep(400 * time.Millisecond) // the beep
		press(c, '1')
		press(c, '#')
		time.Sleep(1100 * time.Millisecond) // the reorder tone
	}
	select {
	case err := <-done:
		if !errors.Is(err, errWrongPIN) || c.Cause != causeRejected {
			t.Errorf("wrong PIN: %v, cause %d", err, c.Cause)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a wrong PIN does not end the call")
	}
}

// TestPIN makes sure that the correct PIN joins the room.
func TestPIN(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp(Config{Rooms: map[string]RoomConfig{"pin": {PIN: "42"}}})
	c, _ := start(ctx, a, "pin")
	time.Sleep(300 * time.Millisecond)
	press(c, '4')
	press(c, '2')
	press(c, '#')
	waitMembers(t, a, "pin", 1)
}

// BenchmarkMix measures one tick of a room whose members all talk, to a sink that drops the frames.
func BenchmarkMix(b *testing.B) {
	for _, n := range []int{3, 10, 50} {
		b.Run(itoa(n), func(b *testing.B) {
			list := make([]*member, n)
			for i := range list {
				list[i] = newMember(sink{}, 0, 0)
			}
			pkt := make([]byte, frameSamples)
			for i := range pkt {
				pkt[i] = byte(i)
			}
			f := media.NewFrame(media.G711u20, frameSamples)
			copy(f.Payload, pkt)
			var sum, out [frameSamples]int32
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				for _, m := range list {
					m.push(f)
				}
				mix(ctx, list, &sum, &out)
			}
		})
	}
}

// itoa formats a small number for a benchmark name.
func itoa(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }

// sink is an endpoint that drops what it gets.
type sink struct{}

func (sink) Format() media.Format                               { return media.G711u20 }
func (sink) ReadFrame(context.Context) (*media.Frame, error)    { select {} }
func (sink) WriteFrame(_ context.Context, f *media.Frame) error { f.Release(); return nil }

// TestControl lists the members of a room, mutes one, and removes it
// as the GUI does.
func TestControl(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp(Config{Open: true})
	c, done := start(ctx, a, "ops")
	waitMembers(t, a, "ops", 1)
	go func() { // drain
		for {
			f, err := c.M.Out.ReadFrame(ctx)
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	ms := a.Members("ops")
	if len(ms) != 1 || ms[0].Muted || ms[0].Joined.IsZero() {
		t.Fatalf("members %+v", ms)
	}
	id := ms[0].ID
	if !a.Mute("ops", id, true) || !a.Members("ops")[0].Muted {
		t.Error("the member is not muted")
	}
	if a.Mute("ops", id+1, true) || a.Kick("other", id) || a.Members("other") != nil {
		t.Error("an unknown member or room must not match")
	}
	if !a.Kick("ops", id) {
		t.Fatal("kick did not find the member")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("kick does not end the call")
	}
	if c.Cause != 16 {
		t.Errorf("cause %d, want 16", c.Cause)
	}
	waitMembers(t, a, "ops", 0)
}

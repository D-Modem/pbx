package jump

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// keyCall is a test call: the app reads the frames of in, and its
// sound goes nowhere.
type keyCall struct {
	moduletest.Call
	in *media.Pipe
}

func (c *keyCall) Media() media.Endpoint { return c }
func (c *keyCall) Format() media.Format  { return c.in.Format() }
func (c *keyCall) ReadFrame(ctx context.Context) (*media.Frame, error) {
	return c.in.ReadFrame(ctx)
}
func (c *keyCall) WriteFrame(_ context.Context, f *media.Frame) error {
	f.Release()
	return nil
}

// press sends the keys of a number, one RFC 4733 end packet for each,
// after a pause.
func (c *keyCall) press(after time.Duration, keys string) {
	go func() {
		time.Sleep(after)
		for i := range len(keys) {
			code, _ := media.EventCode(keys[i])
			f := media.NewFrame(media.G711u20, 0)
			f.Event, f.Timestamp = true, uint32(1000+i*800)
			f.Payload = media.Event{Code: code, End: true, Duration: 800}.Append(f.Payload[:0])
			c.in.WriteFrame(context.Background(), f)
		}
	}()
}

// runHotline runs app.hotline and returns where the call goes.
func runHotline(t *testing.T, call module.Call, args ...string) *module.Goto {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := new(Hotline).Run(ctx, call, args)
	g, ok := errors.AsType[*module.Goto](err)
	if !ok {
		t.Fatalf("%v: %v, want a goto", args, err)
	}
	return g
}

// TestHotline checks a hotline at once, with a context.
func TestHotline(t *testing.T) {
	call := &keyCall{in: media.NewPipe(media.G711u20, 8)}
	g := runHotline(t, call, "2000", "context=lobby")
	if g.Exten != "2000" || g.Context != "lobby" || call.Answered {
		t.Errorf("goto %+v, answered %v", g, call.Answered)
	}
}

// TestWarmLine checks a warm line: no key goes to the fixed number
// after the delay, and a keyed number goes to that number.
func TestWarmLine(t *testing.T) {
	call := &keyCall{in: media.NewPipe(media.G711u20, 8)}
	start := time.Now()
	g := runHotline(t, call, "2000", "delay=1")
	if g.Exten != "2000" || time.Since(start) < time.Second || !call.Answered {
		t.Errorf("no key: goto %+v after %v", g, time.Since(start))
	}
	call = &keyCall{in: media.NewPipe(media.G711u20, 8)}
	call.press(200*time.Millisecond, "201#")
	if g := runHotline(t, call, "2000", "delay=2"); g.Exten != "201" || g.Context != "" {
		t.Errorf("keyed 201: goto %+v", g)
	}
}

// TestHotlineArgs checks the errors of the arguments.
func TestHotlineArgs(t *testing.T) {
	for _, args := range [][]string{nil, {""}, {"2000", "delay=x"}, {"2000", "delay=99"}, {"2000", "ring=5"}} {
		err := new(Hotline).Run(context.Background(), &keyCall{}, args)
		if _, ok := errors.AsType[*module.Goto](err); ok || err == nil {
			t.Errorf("%q: %v", args, err)
		}
	}
}

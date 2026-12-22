package echo

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// loopCall is a test call whose media endpoint is one pipe: what the
// app writes, the test reads.
type loopCall struct {
	in, out  *media.Pipe
	answered bool
	mode     media.Mode
}

func (c *loopCall) ID() string                        { return "test-1" }
func (c *loopCall) Hangup(context.Context, int) error { return nil }
func (c *loopCall) Answer(context.Context) error      { c.answered = true; return nil }
func (c *loopCall) SetMode(m media.Mode) error        { c.mode = m; return nil }
func (c *loopCall) Media() media.Endpoint             { return c }
func (c *loopCall) Format() media.Format              { return c.in.Format() }
func (c *loopCall) ReadFrame(ctx context.Context) (*media.Frame, error) {
	return c.in.ReadFrame(ctx)
}
func (c *loopCall) WriteFrame(ctx context.Context, f *media.Frame) error {
	return c.out.WriteFrame(ctx, f)
}

func TestEchoDataMode(t *testing.T) {
	m, err := module.Load("app.echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	app := m.(module.App)
	call := &loopCall{in: media.NewPipe(media.G711a20, 1), out: media.NewPipe(media.G711a20, 1)}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx, call, []string{"data"}) }()

	f := media.NewFrame(media.G711a20, 160)
	f.Payload[0], f.Payload[159] = 0x55, 0xd5
	call.in.WriteFrame(ctx, f)
	got, err := call.out.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Payload[0] != 0x55 || got.Payload[159] != 0xd5 {
		t.Fatalf("payload changed: %#x %#x", got.Payload[0], got.Payload[159])
	}
	if !call.answered || call.mode != media.ModeData {
		t.Fatalf("answered=%v mode=%v, want true data", call.answered, call.mode)
	}
	cancel()
	<-done
}

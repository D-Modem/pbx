package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/bus"
	"github.com/D-Modem/pbx/guard"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// host gives a socket path to the module.
type host struct{ socket string }

func (h host) Logger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h host) Decode(v any) error {
	b, _ := json.Marshal(Config{Socket: h.socket})
	return json.Unmarshal(b, v)
}

// pipeCall is a call whose media are two pipes.
type pipeCall struct {
	moduletest.Call
	ep *duplex
}

func (c *pipeCall) Media() media.Endpoint { return c.ep }

// duplex is an endpoint: the test writes to in and reads from out.
type duplex struct{ in, out *media.Pipe }

func (d *duplex) Format() media.Format { return d.in.Format() }
func (d *duplex) ReadFrame(ctx context.Context) (*media.Frame, error) {
	return d.in.ReadFrame(ctx)
}
func (d *duplex) WriteFrame(ctx context.Context, f *media.Frame) error {
	return d.out.WriteFrame(ctx, f)
}

// fakeWorker connects to the socket and echoes the audio of each call.
// After closeAfter frames it sends Close with cause 16.
//
//   - apps: the applications in the Hello; "" lists none.
func fakeWorker(t *testing.T, socket, apps string, closeAfter int, opened chan<- *bus.Open) {
	t.Helper()
	nc, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	r, w := bus.NewReader(nc), bus.NewWriter(nc)
	w.Write(0, &bus.Hello{Role: bus.RoleWorker, Name: "fake " + apps, Apps: apps})
	go func() {
		n := 0
		for {
			h, m, err := r.Next()
			if err != nil {
				return
			}
			switch m := m.(type) {
			case *bus.Open:
				o := *m
				opened <- &o
				w.Write(h.Call, &bus.Event{Kind: bus.EventConnect, Text: "CONNECT 33600"})
			case *bus.Audio:
				w.Write(h.Call, m)
				if n++; n == closeAfter {
					w.Write(h.Call, &bus.Close{Cause: 16, Reason: "NO CARRIER"})
				}
			}
		}
	}()
}

func TestWorkerCall(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "bus.sock")
	m, err := module.Load("app.worker", host{socket})
	if err != nil {
		t.Fatal(err)
	}
	app := m.(*App)
	defer app.Close()

	opened := make(chan *bus.Open, 1)
	fakeWorker(t, socket, "", 10, opened)
	for app.Workers() == 0 {
		time.Sleep(time.Millisecond)
	}

	call := &pipeCall{ep: &duplex{in: media.NewPipe(media.G711u20, 64), out: media.NewPipe(media.G711u20, 64)}}
	call.From = &guard.Caller{Authenticated: true, User: "201", Name: "Front desk"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(module.WithDialled(ctx, "9920"), call, []string{"modem", "bbs"}) }()

	o := <-opened
	if o.App != "modem" || o.Args != "bbs" || o.Mode != media.ModeData || o.Format != media.G711u20 {
		t.Fatalf("open %+v", o)
	}
	if o.Caller != "201" || o.CallerName != "Front desk" || o.Dialled != "9920" {
		t.Fatalf("open caller fields %+v", o)
	}
	// A DTMF event does not go to the worker: the worker gets audio only.
	ev := media.NewFrame(media.G711u20, 0)
	ev.Payload, ev.Event = media.Event{Code: 1, End: true}.Append(ev.Payload), true
	call.ep.in.WriteFrame(ctx, ev)
	for i := range 10 {
		f := media.NewFrame(media.G711u20, 160)
		f.Payload[0], f.Payload[159] = byte(i), 0xa5
		call.ep.in.WriteFrame(ctx, f)
		got, err := call.ep.out.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got.Payload[0] != byte(i) || got.Payload[159] != 0xa5 {
			t.Fatalf("frame %d changed", i)
		}
		got.Release()
	}
	if err := <-done; err != nil {
		t.Fatalf("Run: %v, want nil after a normal Close", err)
	}
	if !call.Answered || call.Mode != media.ModeData {
		t.Fatalf("answered %v, mode %v", call.Answered, call.Mode)
	}
}

func TestNoWorker(t *testing.T) {
	m, err := module.Load("app.worker", host{filepath.Join(t.TempDir(), "bus.sock")})
	if err != nil {
		t.Fatal(err)
	}
	defer module.Close(m)
	call := new(moduletest.Call)
	if err := m.(*App).Run(context.Background(), call, []string{"modem"}); err == nil || call.Cause != 34 {
		t.Fatalf("err %v cause %d, want ErrNoWorker and cause 34", err, call.Cause)
	}
}

func TestWorkerGone(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "bus.sock")
	m, err := module.Load("app.worker", host{socket})
	if err != nil {
		t.Fatal(err)
	}
	app := m.(*App)
	defer app.Close()

	nc, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	bus.NewWriter(nc).Write(0, &bus.Hello{Role: bus.RoleWorker, Name: "short-lived"})
	for app.Workers() == 0 {
		time.Sleep(time.Millisecond)
	}
	call := &pipeCall{ep: &duplex{in: media.NewPipe(media.G711u20, 4), out: media.NewPipe(media.G711u20, 4)}}
	done := make(chan error, 1)
	go func() { done <- app.Run(context.Background(), call, []string{"modem"}) }()
	time.Sleep(50 * time.Millisecond)
	nc.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run returned nil after the worker went away")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not end after the worker went away")
	}
}

// TestPickByApp checks that a call goes only to a worker that lists
// its application, and that a worker with no list takes all calls.
func TestPickByApp(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "bus.sock")
	m, err := module.Load("app.worker", host{socket})
	if err != nil {
		t.Fatal(err)
	}
	app := m.(*App)
	defer app.Close()

	modem, diag := make(chan *bus.Open, 4), make(chan *bus.Open, 4)
	fakeWorker(t, socket, "modem fax", 1, modem)
	fakeWorker(t, socket, "diag fax", 1, diag)
	for app.Workers() < 2 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, want := range []string{"diag", "modem", "diag"} {
		call := &pipeCall{ep: &duplex{in: media.NewPipe(media.G711u20, 4), out: media.NewPipe(media.G711u20, 4)}}
		go app.Run(ctx, call, []string{want, "diag-full"})
		var got string
		select {
		case <-modem:
			got = "modem"
		case <-diag:
			got = "diag"
		case <-ctx.Done():
			t.Fatal("no Open")
		}
		if got != want {
			t.Fatalf("a %s call went to the %s worker", want, got)
		}
		call.ep.in.Close()
	}
	call := new(moduletest.Call)
	if err := app.Run(ctx, call, []string{"voicemail"}); !errors.Is(err, ErrNoWorker) || call.Cause != 34 {
		t.Fatalf("an application of no worker: %v, cause %d", err, call.Cause)
	}
}

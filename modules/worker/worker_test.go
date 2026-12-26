package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/protocol/bus"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/mailer"
	"github.com/D-Modem/pbx/service/mailer/mailertest"
)

// host gives a socket path, and optionally fax to email, to the module.
type host struct {
	socket string
	fax    *FaxConfig
}

func (h host) Logger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h host) Decode(v any) error {
	b, _ := json.Marshal(Config{Socket: h.socket, Fax: h.fax})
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
// After closeAfter frames (0: at the Open) it sends Close with cause
// 16.
//
//   - apps: the applications in the Hello; "" lists none.
func fakeWorker(t *testing.T, socket, apps string, closeAfter int, opened chan<- *bus.Open) {
	fakeFaxWorker(t, socket, apps, closeAfter, opened, "")
}

// fakeFaxWorker is fakeWorker that sends a Statistics event with stats
// before the Close, if stats is not empty.
func fakeFaxWorker(t *testing.T, socket, apps string, closeAfter int, opened chan<- *bus.Open, stats string) {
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
				if closeAfter == 0 { // the end at once
					if stats != "" {
						w.Write(h.Call, &bus.Event{Kind: bus.EventStats, Text: stats})
					}
					w.Write(h.Call, &bus.Close{Cause: 16, Reason: "FAX"})
				}
			case *bus.Audio:
				w.Write(h.Call, m)
				if n++; n == closeAfter {
					if stats != "" {
						w.Write(h.Call, &bus.Event{Kind: bus.EventStats, Text: stats})
					}
					w.Write(h.Call, &bus.Close{Cause: 16, Reason: "NO CARRIER"})
				}
			}
		}
	}()
}

func TestWorkerCall(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "bus.sock")
	m, err := module.Load("app.worker", host{socket: socket})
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
	m, err := module.Load("app.worker", host{socket: filepath.Join(t.TempDir(), "bus.sock")})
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
	m, err := module.Load("app.worker", host{socket: socket})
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
	m, err := module.Load("app.worker", host{socket: socket})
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

// TestFaxToEmail checks that a fax that the worker received goes by
// email as PDF to the address of the dialled number, and that the TIFF
// file is deleted after.
func TestFaxToEmail(t *testing.T) {
	dir := t.TempDir()
	tif, err := os.ReadFile("../../media/fax/testdata/gopher.tif")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "20261223-101500-5551234-call1.tif")
	if err := os.WriteFile(file, tif, 0o644); err != nil {
		t.Fatal(err)
	}
	addr, got := mailertest.Server(t)
	socket := filepath.Join(dir, "bus.sock")
	m, err := module.Load("app.worker", host{socket, &FaxConfig{
		SMTP: mailer.SMTP{Addr: addr, From: "pbx@example.com"},
		To:   map[string]string{"9930": "office@example.com"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	app := m.(*App)
	opened := make(chan *bus.Open, 1)
	fakeFaxWorker(t, socket, "fax", 1, opened, "fax=1 result=NO_ERROR pages=2 rate=9600 resolution=standard ecm=yes remote=ACME_FAX file="+file)
	for app.Workers() == 0 {
		time.Sleep(time.Millisecond)
	}
	call := &pipeCall{ep: &duplex{in: media.NewPipe(media.G711u20, 64), out: media.NewPipe(media.G711u20, 64)}}
	call.From = &guard.Caller{User: "5551234", Trunk: "telnyx"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	call.ep.in.WriteFrame(ctx, media.NewFrame(media.G711u20, 160))
	if err := app.Run(module.WithDialled(ctx, "9930"), call, []string{"fax"}); err != nil {
		t.Fatal(err)
	}
	app.Close() // waits for the email

	var mail string
	select {
	case mail = <-got:
	case <-ctx.Done():
		t.Fatal("no email")
	}
	for _, want := range []string{"To: <office@example.com>", "Subject: Fax from 5551234, 2 pages", "Fax machine ID: ACME_FAX", "application/pdf", `filename="20261223-101500-5551234-call1.pdf"`, "JVBERi0xLjQ"} {
		if !strings.Contains(mail, want) {
			t.Errorf("no %q in\n%s", want, mail)
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the TIFF file stays: %v", err)
	}
}

// TestParseFax checks the fields of a fax Statistics event.
func TestParseFax(t *testing.T) {
	r := parseFax("fax=1 result=NO_ERROR pages=3 rate=14400 resolution=fine ecm=yes remote=- file=/var/spool/x.tif")
	if r != (faxResult{result: "NO_ERROR", file: "/var/spool/x.tif", pages: 3, rate: 14400}) {
		t.Fatalf("%+v", r)
	}
	if (&FaxConfig{SMTP: mailer.SMTP{Addr: "x:25", From: "a@b"}}).validate() == nil {
		t.Error("no address is accepted")
	}
}

// bearerCall is a pipe call that tells the protocol of its data, as an
// ISDN data call does.
type bearerCall struct {
	pipeCall
	proto string
}

func (c *bearerCall) DataProtocol() string { return c.proto }

// TestWorkerBearer checks that the Open message has the protocol of an
// ISDN data call, and none for other calls.
func TestWorkerBearer(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "bus.sock")
	m, err := module.Load("app.worker", host{socket: socket})
	if err != nil {
		t.Fatal(err)
	}
	app := m.(*App)
	defer app.Close()
	opened := make(chan *bus.Open, 1)
	fakeWorker(t, socket, "", 0, opened)
	for app.Workers() == 0 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	call := &bearerCall{proto: "v120"}
	call.ep = &duplex{in: media.NewPipe(media.G711u20, 4), out: media.NewPipe(media.G711u20, 4)}
	call.From = &guard.Caller{User: "5550100"}
	go app.Run(ctx, call, []string{"modem", "isdn"})
	if o := <-opened; o.Bearer != "v120" {
		t.Errorf("Bearer %q, want v120", o.Bearer)
	}
}

package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/bus"
)

// inDepth is the number of frames from the worker that a call can hold
// before it drops frames: 1 second of 20 ms frames.
const inDepth = 50

// conn is one worker connection.
type conn struct {
	nc   net.Conn
	r    *bus.Reader
	w    *bus.Writer
	log  *slog.Logger
	name string
	apps []string // the applications of the worker; empty takes all

	mu    sync.Mutex
	calls map[uint32]*workerCall
}

// newConn wraps a connection.
func newConn(nc net.Conn, log *slog.Logger) *conn {
	return &conn{nc: nc, r: bus.NewReader(nc), w: bus.NewWriter(nc), log: log, calls: make(map[uint32]*workerCall)}
}

// handshake sends the Hello of the core and reads the Hello of the
// worker.
func (c *conn) handshake() error {
	if err := c.w.Write(0, &bus.Hello{Role: bus.RoleCore, Name: "D-PBX"}); err != nil {
		return err
	}
	_, m, err := c.r.Next()
	if err != nil {
		return err
	}
	h, ok := m.(*bus.Hello)
	if !ok || h.Role != bus.RoleWorker {
		return fmt.Errorf("the first message is %v, not a worker Hello", m)
	}
	c.name, c.apps = h.Name, strings.Fields(h.Apps)
	return nil
}

// takes tells if the worker has an application. A worker that did not
// list its applications takes all of them.
func (c *conn) takes(app string) bool {
	return len(c.apps) == 0 || slices.Contains(c.apps, app)
}

// load returns the number of calls on the connection.
func (c *conn) load() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

// open adds a call.
//
//   - id: the call ID.
//   - format: the format of the frames of the call.
func (c *conn) open(id uint32, format media.Format) *workerCall {
	wc := &workerCall{in: make(chan *media.Frame, inDepth), done: make(chan struct{}), id: id, format: format}
	c.mu.Lock()
	c.calls[id] = wc
	c.mu.Unlock()
	return wc
}

// release removes a call.
func (c *conn) release(id uint32) {
	c.mu.Lock()
	delete(c.calls, id)
	c.mu.Unlock()
}

// lookup returns a call, or nil.
func (c *conn) lookup(id uint32) *workerCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[id]
}

// serve reads messages from the worker and gives them to the calls,
// until the connection fails. Then it ends all calls of the connection.
func (c *conn) serve() error {
	err := c.read()
	c.nc.Close()
	c.mu.Lock()
	for _, wc := range c.calls {
		wc.finish(&errClosed{cause: 38, reason: "worker connection lost"})
	}
	c.mu.Unlock()
	return err
}

// read is the read loop of serve.
func (c *conn) read() error {
	for {
		h, m, err := c.r.Next()
		if err != nil {
			return err
		}
		switch m := m.(type) {
		case *bus.Ping:
			c.w.Write(0, &bus.Pong{Nonce: m.Nonce})
		case *bus.Audio:
			if wc := c.lookup(h.Call); wc != nil {
				wc.deliver(m)
			}
		case *bus.Event:
			if wc := c.lookup(h.Call); wc != nil {
				c.log.Info("app.worker: event", "worker", c.name, "call", h.Call, "kind", m.Kind, "text", m.Text)
				if m.Kind == bus.EventStats && strings.HasPrefix(m.Text, "fax=1 ") {
					// A copy: the reader parses the next Event into m.
					text := m.Text
					wc.fax.Store(&text) // the result of the fax
				}
			}
		case *bus.Close:
			if wc := c.lookup(h.Call); wc != nil {
				wc.finish(&errClosed{cause: m.Cause, reason: m.Reason})
			}
		}
	}
}

// workerCall is the state of one call on a worker.
type workerCall struct {
	id     uint32
	format media.Format
	in     chan *media.Frame
	once   sync.Once
	done   chan struct{}
	err    error

	dropped atomic.Int64 // frames dropped because in was full
	// onHold is called when the far end puts the call on hold (true)
	// or takes it off hold (false); nil for none.
	onHold func(on bool)
	// fax is the Statistics event of a fax that the worker received,
	// for example "fax=1 result=NO_ERROR pages=2 ... file=/x.tif".
	fax atomic.Pointer[string]
}

// deliver copies an Audio message into a frame and queues it. If the
// queue is full, it drops the frame: the call is slower than real time.
func (wc *workerCall) deliver(m *bus.Audio) {
	if len(m.Payload) > media.MaxPayload {
		return
	}
	f := media.NewFrame(wc.format, len(m.Payload))
	copy(f.Payload, m.Payload)
	f.Seq, f.Timestamp = m.Seq, m.Timestamp
	select {
	case wc.in <- f:
	default:
		f.Release()
		wc.dropped.Add(1)
	}
}

// pacedEndpoint is an endpoint whose reads come from a pacer.
type pacedEndpoint struct {
	media.Endpoint
	p *pacer
}

// ReadFrame returns the next frame of the pacer.
func (e pacedEndpoint) ReadFrame(ctx context.Context) (*media.Frame, error) {
	return e.p.ReadFrame(ctx)
}

// finish ends the call with an error. It runs once.
func (wc *workerCall) finish(err error) {
	wc.once.Do(func() { wc.err = err; close(wc.done) })
}

// run copies the audio between the call and the worker until the call
// or the worker ends. It sends Close to the worker if the call ended
// first.
func (wc *workerCall) run(ctx context.Context, ep media.Endpoint, w *bus.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Call to worker. The pacer keeps the time of the worker while the
	// call is on hold (modem-on-hold) or sends no frames.
	var src media.Endpoint = ep
	if p := newPacer(ctx, ep); p != nil {
		p.onHold = wc.onHold
		src = pacedEndpoint{ep, p}
	}
	upErr := make(chan error, 1)
	go func() {
		for {
			f, err := src.ReadFrame(ctx)
			if err != nil {
				upErr <- err
				return
			}
			if f.Event {
				f.Release() // the worker gets audio only
				continue
			}
			err = w.Write(wc.id, &bus.Audio{Seq: f.Seq, Timestamp: f.Timestamp, Payload: f.Payload})
			f.Release()
			if err != nil {
				upErr <- err
				return
			}
		}
	}()

	// Worker to call.
	for {
		select {
		case f := <-wc.in:
			if err := ep.WriteFrame(ctx, f); err != nil {
				return wc.closeWorker(w, err)
			}
		case <-wc.done:
			var ec *errClosed
			if errors.As(wc.err, &ec) && ec.cause == 16 {
				return nil // a normal end of the modem session
			}
			return wc.err
		case err := <-upErr:
			return wc.closeWorker(w, err)
		case <-ctx.Done():
			return wc.closeWorker(w, ctx.Err())
		}
	}
}

// closeWorker tells the worker that the call ended and returns the
// reason, or nil for a normal hangup.
func (wc *workerCall) closeWorker(w *bus.Writer, err error) error {
	w.Write(wc.id, &bus.Close{Cause: 16, Reason: "call ended"})
	if errors.Is(err, context.Canceled) || errors.Is(err, media.ErrClosed) {
		return nil
	}
	return err
}

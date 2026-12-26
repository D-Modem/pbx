package isdn

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/isdn/q921"
	"github.com/D-Modem/pbx/service/guard"
)

// pipe is a one-way queue of byte strings.
type pipe chan []byte

// dEnd is one end of a simulated D channel.
type dEnd struct {
	in, out pipe
	done    chan struct{}
	once    sync.Once
}

func (d *dEnd) ReadFrame(buf []byte) (int, error) {
	select {
	case b := <-d.in:
		return copy(buf, b), nil
	case <-d.done:
		return 0, q921.ErrClosed
	}
}

func (d *dEnd) WriteFrame(b []byte) error {
	select {
	case d.out <- append([]byte(nil), b...):
	default:
	}
	return nil
}

func (d *dEnd) Close() error { d.once.Do(func() { close(d.done) }); return nil }

// bEnd is one end of a simulated B channel.
type bEnd struct {
	in, out chan *media.Frame
	format  media.Format
	done    chan struct{}
	once    sync.Once
}

func (b *bEnd) Format() media.Format { return b.format }

func (b *bEnd) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case f := <-b.in:
		return f, nil
	case <-b.done:
		return nil, media.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *bEnd) WriteFrame(_ context.Context, f *media.Frame) error {
	select {
	case b.out <- f:
	default:
		f.Release()
	}
	return nil
}

func (b *bEnd) Close() error { b.once.Do(func() { close(b.done) }); return nil }

// wire is a simulated line between two spans: the side 0 and the
// side 1.
type wire struct {
	d  [2]pipe
	mu sync.Mutex
	b  map[int]*[2]chan *media.Frame
}

// end is the line as one side sees it.
type end struct {
	w    *wire
	side int
}

func newWire() *wire {
	return &wire{d: [2]pipe{make(pipe, 64), make(pipe, 64)}, b: make(map[int]*[2]chan *media.Frame)}
}

func (e end) D() (q921.Transport, error) {
	return &dEnd{in: e.w.d[1-e.side], out: e.w.d[e.side], done: make(chan struct{})}, nil
}

func (e end) B(ts int, _ bool) (bchan, error) {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	p := e.w.b[ts]
	if p == nil {
		p = &[2]chan *media.Frame{make(chan *media.Frame, 16), make(chan *media.Frame, 16)}
		e.w.b[ts] = p
	}
	return &bEnd{in: p[1-e.side], out: p[e.side], format: media.G711a20, done: make(chan struct{})}, nil
}

// echoRouter answers and echoes until the call ends.
type echoRouter struct {
	dests   chan string
	callers chan guard.Caller
}

// Route answers the call and sends back its audio. The number 17 is
// busy.
func (r *echoRouter) Route(ctx context.Context, call module.Call, dest string) error {
	r.dests <- dest
	r.callers <- call.Caller()
	if dest == "17" {
		return &module.DialError{Cause: 17, Text: "busy"}
	}
	call.Ring(ctx)
	call.Answer(ctx)
	m := call.Media()
	for {
		f, err := m.ReadFrame(ctx)
		if err != nil {
			return nil
		}
		m.WriteFrame(ctx, f)
	}
}

// start runs a channel with one span on a side of a wire.
func start(t *testing.T, sc SpanConfig, e end) (*Channel, *echoRouter) {
	t.Helper()
	c, err := newChannel(Config{Spans: []SpanConfig{sc}}, nil, map[string]line{sc.Name: e})
	if err != nil {
		t.Fatal(err)
	}
	r := &echoRouter{dests: make(chan string, 4), callers: make(chan guard.Caller, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Receive(ctx, r); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return c, r
}

func TestCallOverLine(t *testing.T) {
	for _, typ := range []string{"pri", "bri"} {
		w := newWire()
		user, _ := start(t, SpanConfig{Name: "telco", Type: typ, Channel: 1}, end{w, 0})
		_, rn := start(t, SpanConfig{Name: "pbx", Type: typ, Side: "network", Channel: 1, Context: "from-pbx"}, end{w, 1})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		var l module.Leg
		for {
			var err error
			l, err = user.Dial(ctx, "isdn:+15551000@telco", module.DialOptions{From: "200", Mode: media.ModeData})
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond) // the data link is not up yet
		}
		if d := <-rn.dests; d != "+15551000" {
			t.Errorf("%s: dest %q", typ, d)
		}
		if c := <-rn.callers; c.User != "200" || c.Trunk != "pbx" || c.Context != "from-pbx" {
			t.Errorf("%s: caller %+v", typ, c)
		}
		m := l.Media()
		for i := range 5 {
			f := media.NewFrame(m.Format(), 160)
			f.Payload[7] = byte(i)
			m.WriteFrame(ctx, f)
			got, err := m.ReadFrame(ctx)
			if err != nil || got.Payload[7] != byte(i) {
				t.Fatalf("%s: frame %d: %v", typ, i, err)
			}
			got.Release()
		}
		l.Hangup(ctx, 16)
		_, err := user.Dial(ctx, "isdn:17@telco", module.DialOptions{})
		var de *module.DialError
		if !errors.As(err, &de) || de.Cause != 17 {
			t.Errorf("%s: busy: %v", typ, err)
		}
		cancel()
	}
}

func TestConfig(t *testing.T) {
	ok := SpanConfig{Name: "x", Channel: 1}
	for _, f := range []func(*SpanConfig){
		func(s *SpanConfig) { s.Channel = 0 },
		func(s *SpanConfig) { s.Type = "j1" },
		func(s *SpanConfig) { s.Side = "both" },
		func(s *SpanConfig) { s.Law = "g722" },
		func(s *SpanConfig) { s.BChannels = "1-40" },
		func(s *SpanConfig) { s.PTMP = true },
		func(s *SpanConfig) { s.Side, s.CallCompletion = "network", true },
		func(s *SpanConfig) { s.Protocol = "ss7" },
		func(s *SpanConfig) { s.Type, s.Protocol = "bri", "dpnss" },
		func(s *SpanConfig) { s.Protocol, s.MWI = "dpnss", map[string]string{"201": "4201"} },
		func(s *SpanConfig) { s.Protocol, s.CallCompletion = "qsig", true },
		func(s *SpanConfig) { s.MWI = map[string]string{"201": "4201"} },
	} {
		sc := ok
		f(&sc)
		if _, err := New(Config{Spans: []SpanConfig{sc}}, nil); err == nil {
			t.Errorf("%+v accepted", sc)
		}
	}
	c, err := New(Config{Spans: []SpanConfig{{Name: "t1", Channel: 25, Law: "ulaw"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dl := c.spans[0].line.(*dahdiLine); dl.d != 24 || dl.base != 25 {
		t.Errorf("%+v", dl)
	}
	if got, _ := parseRanges("1-3, 5"); len(got) != 4 || got[3] != 5 {
		t.Errorf("%v", got)
	}
}

package q921

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pipe is one end of a simulated D channel.
type pipe struct {
	in, out chan []byte
	drop    func(b []byte) bool // drops some frames that this end sends
	closed  chan struct{}
	once    sync.Once
}

// newPipe makes the two ends of a D channel.
func newPipe() (*pipe, *pipe) {
	ab, ba := make(chan []byte, 256), make(chan []byte, 256)
	return &pipe{in: ba, out: ab, closed: make(chan struct{})}, &pipe{in: ab, out: ba, closed: make(chan struct{})}
}

func (p *pipe) ReadFrame(buf []byte) (int, error) {
	select {
	case b := <-p.in:
		return copy(buf, b), nil
	case <-p.closed:
		return 0, ErrClosed
	}
}

func (p *pipe) WriteFrame(b []byte) error {
	if p.drop != nil && p.drop(b) {
		return nil
	}
	select {
	case p.out <- append([]byte(nil), b...):
	default:
	}
	return nil
}

func (p *pipe) Close() error { p.once.Do(func() { close(p.closed) }); return nil }

func TestFrames(t *testing.T) {
	for _, f := range []Frame{
		{SAPI: 0, TEI: 0, Command: true, Kind: I, NS: 5, NR: 9, PF: true, Info: []byte{8, 2}},
		{SAPI: 0, TEI: 64, Kind: RR, NR: 127, PF: true},
		{SAPI: 0, TEI: 0, Command: true, Kind: SABME, PF: true},
		{SAPI: 63, TEI: 127, Command: true, Kind: UI, Info: []byte{15, 1, 2, 1, 255}},
		{SAPI: 0, TEI: 1, Kind: UA, PF: true},
	} {
		for _, network := range []bool{false, true} {
			b := f.Append(nil, network)
			// The far end reads with the other side.
			got, err := Decode(b, !network)
			if err != nil || got.Kind != f.Kind || got.Command != f.Command || got.NS != f.NS || got.NR != f.NR || got.PF != f.PF || got.TEI != f.TEI || got.SAPI != f.SAPI || string(got.Info) != string(f.Info) {
				t.Errorf("%+v from network=%v: %+v %v", f, network, got, err)
			}
		}
	}
	// SABME with P from the user side, TEI 0: a capture.
	f, err := Decode([]byte{0x00, 0x01, 0x7f}, true)
	if err != nil || f.Kind != SABME || !f.PF || !f.Command {
		t.Errorf("%+v %v", f, err)
	}
}

// start runs a user and a network link on a pipe.
func start(t *testing.T, cfg Config, user, network *pipe) (*Link, *Link) {
	t.Helper()
	cfg.T200 = 50 * time.Millisecond
	u := New(user, cfg)
	cfg.Network = true
	n := New(network, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); <-u.Done(); <-n.Done() })
	go u.Run(ctx)
	go n.Run(ctx)
	return u, n
}

// receive reads n messages and checks their order.
func receive(t *testing.T, l *Link, n int, prefix string) {
	t.Helper()
	for i := range n {
		select {
		case m := <-l.Messages():
			if want := fmt.Sprintf("%s%d", prefix, i); string(m) != want {
				t.Errorf("got %q, want %q", m, want)
				return
			}
		case <-time.After(10 * time.Second):
			t.Errorf("message %d missing", i)
			return
		}
	}
}

func TestLinkBothWays(t *testing.T) {
	pu, pn := newPipe()
	u, n := start(t, Config{}, pu, pn)
	go func() {
		for i := range 300 {
			u.Send(fmt.Appendf(nil, "u%d", i))
			n.Send(fmt.Appendf(nil, "n%d", i))
		}
	}()
	done := make(chan struct{})
	go func() { receive(t, u, 300, "n"); close(done) }()
	receive(t, n, 300, "u")
	<-done
}

func TestLinkLoss(t *testing.T) {
	pu, pn := newPipe()
	var count atomic.Int64
	// Drop every fifth I frame from the user side.
	pu.drop = func(b []byte) bool { return len(b) > 3 && b[2]&1 == 0 && count.Add(1)%5 == 0 }
	u, n := start(t, Config{}, pu, pn)
	for i := range 50 {
		u.Send(fmt.Appendf(nil, "u%d", i))
	}
	receive(t, n, 50, "u")
	_ = u
}

func TestTEIAssignment(t *testing.T) {
	pu, pn := newPipe()
	u := New(pu, Config{PTMP: true, T200: 50 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); <-u.Done() }()
	go u.Run(ctx)
	// The network: answer the TEI request, then the SABME.
	var req Frame
	for {
		b := <-pn.in
		f, err := Decode(b, true)
		if err == nil && f.SAPI == SAPIMgmt && len(f.Info) == 5 && f.Info[3] == teiRequest {
			req = f
			break
		}
	}
	pn.WriteFrame(Frame{SAPI: SAPIMgmt, TEI: TEIGroup, Command: true, Kind: UI,
		Info: []byte{teiEntity, req.Info[1], req.Info[2], teiAssigned, 70<<1 | 1}}.Append(nil, true))
	for {
		f, err := Decode(<-pn.in, true)
		if err == nil && f.Kind == SABME {
			if f.TEI != 70 {
				t.Fatalf("SABME with TEI %d", f.TEI)
			}
			break
		}
	}
}

func BenchmarkFrame(b *testing.B) {
	f := Frame{SAPI: 0, TEI: 0, Command: true, Kind: I, NS: 5, NR: 9, Info: make([]byte, 40)}
	buf := make([]byte, 0, 64)
	b.ReportAllocs()
	for b.Loop() {
		buf = f.Append(buf[:0], false)
		Decode(buf, true)
	}
}

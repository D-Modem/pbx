package r2

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/mfr2"
	"github.com/D-Modem/pbx/protocol/dahdi"
	"github.com/D-Modem/pbx/protocol/r2"
)

// The states of a timeslot.
const (
	stateIdle = iota
	stateIn   // an incoming call
	stateOut  // an outgoing call
)

// errTimeout tells that a line signal did not come in time.
var errTimeout = errors.New("r2: no line signal in time")

// timeslot is one trunk of a span: its DAHDI channel while it is open,
// the received line signal, and the audio.
type timeslot struct {
	s *span
	n int

	mu      sync.Mutex
	dev     slot              // nil while closed
	state   int               // stateIdle, stateIn or stateOut
	rx      byte              // the received A and B bits
	changed chan struct{}     // closed and replaced at each change of rx
	frames  chan *media.Frame // the audio of the far end; made by resolve
}

// serve runs an open timeslot until ctx ends or the channel fails: it
// reads the audio and the line signals, and calls incoming for each
// seize of the far end.
//
//   - ctx: the life of the channel.
//   - dev: the open channel.
//   - incoming: takes an incoming call; it returns when the call ends.
func (t *timeslot) serve(ctx context.Context, dev slot, incoming func(context.Context)) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t.mu.Lock()
	t.dev, t.state, t.changed, t.rx = dev, stateIdle, make(chan struct{}), 0xff // not a signal: readBits sets it
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.dev = nil
		t.mu.Unlock()
	}()
	dev.SetBits(t.s.v.Bits(r2.LineIdle))
	t.readBits(dev)
	go t.read(ctx, dev, cancel)
	go func() {
		for {
			select {
			case ev := <-dev.Events():
				if ev.Kind == dahdi.EventBits {
					t.readBits(dev)
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	for ctx.Err() == nil {
		// Wait for a seize of the far end while the timeslot is idle.
		if err := t.wait(ctx, func(ab byte) bool { return ab == r2.LineSeize && t.state == stateIdle }, 0); err != nil {
			return
		}
		if t.claim(stateIn) {
			incoming(ctx)
		}
	}
}

// read reads the audio of the channel into frames until the channel
// fails. The reads also give the line signal events.
//
//   - ctx: the life of the timeslot.
//   - dev: the open channel.
//   - fail: ends the timeslot.
func (t *timeslot) read(ctx context.Context, dev slot, fail context.CancelFunc) {
	for {
		f, err := dev.ReadFrame(ctx)
		if err != nil {
			if ctx.Err() == nil {
				t.s.log.Warn("r2: read", "timeslot", t.n, "err", err)
			}
			fail()
			return
		}
		select {
		case t.frames <- f:
		default:
			f.Release() // nobody reads the audio now
		}
	}
}

// readBits reads the received bits, and wakes the waiters when they
// changed.
//
//   - dev: the open channel.
func (t *timeslot) readBits(dev slot) {
	abcd, err := dev.Bits()
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if ab := r2.AB(abcd); ab != t.rx {
		t.rx = ab
		close(t.changed)
		t.changed = make(chan struct{})
	}
}

// wait waits until cond is true for the received A and B bits. cond
// runs with the lock of the timeslot.
//
//   - ctx: ends the wait.
//   - cond: the condition.
//   - limit: the longest wait; 0 for no limit.
func (t *timeslot) wait(ctx context.Context, cond func(ab byte) bool, limit time.Duration) error {
	var timeout <-chan time.Time
	if limit > 0 {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		timeout = timer.C
	}
	for {
		t.mu.Lock()
		ok, ch := cond(t.rx), t.changed
		t.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-ch:
		case <-timeout:
			return errTimeout
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// claim takes an idle timeslot for a call.
//
//   - state: stateIn or stateOut.
func (t *timeslot) claim(state int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dev == nil || t.state != stateIdle || (state == stateOut && t.rx != r2.LineIdleBack) {
		return false
	}
	t.state = state
	return true
}

// release makes the timeslot idle.
func (t *timeslot) release() {
	t.mu.Lock()
	t.state = stateIdle
	t.mu.Unlock()
}

// send sets the line signal that the timeslot sends.
//
//   - ab: the A and B bits.
func (t *timeslot) send(ab byte) {
	t.mu.Lock()
	dev := t.dev
	t.mu.Unlock()
	if dev != nil {
		dev.SetBits(t.s.v.Bits(ab))
	}
}

// flush drops the audio that nobody read.
func (t *timeslot) flush() {
	for {
		select {
		case f := <-t.frames:
			f.Release()
		default:
			return
		}
	}
}

// mfPath sends and detects the register tones of a timeslot (r2.MF).
// For each frame that it reads, it writes a frame of its tone.
type mfPath struct {
	t     *timeslot
	dir   mfr2.Direction // the direction of the tones that it sends
	heard chan int
	mu    sync.Mutex
	gen   *mfr2.Generator
	done  chan struct{}
}

// startMF starts the register path of a call.
//
//   - ctx: the call; the path stops when it ends, or at stop.
//   - t: the timeslot.
//   - dir: the direction of the tones that this side sends.
func startMF(ctx context.Context, t *timeslot, dir mfr2.Direction) *mfPath {
	t.flush()
	m := &mfPath{t: t, dir: dir, heard: make(chan int, 32), gen: mfr2.NewGenerator(dir), done: make(chan struct{})}
	go m.run(ctx)
	return m
}

// Send changes the tone.
//
//   - tone: 1 to 15, or 0 to stop.
func (m *mfPath) Send(tone int) {
	m.mu.Lock()
	m.gen.Set(tone)
	m.mu.Unlock()
}

// Heard gives the changes of the tone of the far end.
func (m *mfPath) Heard() <-chan int { return m.heard }

// stop ends the path. The audio then goes to the call.
func (m *mfPath) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-m.done:
	default:
		close(m.done)
	}
}

// run detects the tones of the far end and sends the tone of this
// side, one frame for each frame that it reads.
//
//   - ctx: the call.
func (m *mfPath) run(ctx context.Context) {
	format := m.t.s.format()
	decode, encode := g711.DecodeALaw, g711.EncodeALaw
	if format.Codec == media.CodecPCMU {
		decode, encode = g711.DecodeULaw, g711.EncodeULaw
	}
	det := mfr2.NewDetector(1 - m.dir)
	pcm := make([]int16, dahdi.BlockSize)
	report := func(tone int) {
		select {
		case m.heard <- tone:
		default:
		}
	}
	for {
		var f *media.Frame
		select {
		case f = <-m.t.frames:
		case <-m.done:
			return
		case <-ctx.Done():
			return
		}
		for i, b := range f.Payload {
			pcm[i] = decode(b)
		}
		det.Write(pcm[:len(f.Payload)], report)
		f.Release()
		m.mu.Lock()
		m.gen.Read(pcm)
		m.mu.Unlock()
		out := media.NewFrame(format, dahdi.BlockSize)
		for i, s := range pcm {
			out.Payload[i] = encode(s)
		}
		m.t.mu.Lock()
		dev := m.t.dev
		m.t.mu.Unlock()
		if dev == nil {
			out.Release()
			return
		}
		dev.WriteFrame(ctx, out)
	}
}

// audio is the audio of a call on a timeslot (media.Endpoint).
type audio struct {
	t     *timeslot
	ended <-chan struct{}
}

// Format returns the G.711 format of the span.
func (a audio) Format() media.Format { return a.t.s.format() }

// ReadFrame returns the next frame of the far end.
//
//   - ctx: ends the wait.
func (a audio) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case f := <-a.t.frames:
		return f, nil
	case <-a.ended:
		return nil, media.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WriteFrame sends a frame to the far end.
//
//   - ctx: not used.
//   - f: the frame; the timeslot owns it after the call.
func (a audio) WriteFrame(ctx context.Context, f *media.Frame) error {
	select {
	case <-a.ended:
		f.Release()
		return media.ErrClosed
	default:
	}
	a.t.mu.Lock()
	dev := a.t.dev
	a.t.mu.Unlock()
	if dev == nil {
		f.Release()
		return media.ErrClosed
	}
	return dev.WriteFrame(ctx, f)
}

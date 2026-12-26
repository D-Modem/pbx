package fxs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// eventFlash is the RFC 4733 event code of a hook flash.
const eventFlash = 16

// session is one call of a phone: the audio endpoint of the call. The
// phone can have two calls (call waiting): only the active session
// gets the audio of the phone, and only its writes go to the phone.
type session struct {
	l      *line
	id     string
	in     chan *media.Frame // the audio and the keys of the phone
	done   chan struct{}     // closed when the call ends
	once   sync.Once
	cancel context.CancelFunc // ends the context of the call
	data   atomic.Bool        // a modem or fax call: no key detection

	pmu    sync.Mutex
	player context.CancelFunc // stops the ringback; nil if none

	seq uint16 // the sequence numbers of the key events
	ts  uint32
}

// newSession makes a session of a line.
func (l *line) newSession(ctx context.Context) (*session, context.Context) {
	l.seq++
	ctx, cancel := context.WithCancel(ctx)
	return &session{l: l, id: fmt.Sprintf("fxs-%s-%d", l.cfg.Name, l.seq), in: make(chan *media.Frame, 16),
		done: make(chan struct{}), cancel: cancel}, ctx
}

// ID returns the line and a call number.
func (s *session) ID() string { return s.id }

// Media returns the audio of the call.
func (s *session) Media() media.Endpoint { return s }

// Format returns the G.711 law of the line.
func (s *session) Format() media.Format { return s.l.port.Format() }

// ReadFrame returns the next frame of the phone: audio, or a key or a
// hook flash as an RFC 4733 event.
func (s *session) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case f := <-s.in:
		return f, nil
	case <-s.done:
		return nil, media.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WriteFrame plays a frame to the phone, if the call is the active
// call. It stops the ringback of the session.
func (s *session) WriteFrame(ctx context.Context, f *media.Frame) error {
	s.stopTone()
	return s.write(ctx, f)
}

// write plays a frame to the phone if the call is active, and drops it
// if not. Events are dropped: the phone gets no RFC 4733 events.
func (s *session) write(ctx context.Context, f *media.Frame) error {
	select {
	case <-s.done:
		f.Release()
		return media.ErrClosed
	default:
	}
	if f.Event || f.CN || s.l.active.Load() != s {
		f.Release()
		return nil
	}
	return s.l.port.WriteFrame(ctx, f)
}

// deliver gives a frame of the phone to the session. If the reader is
// late, the frame is dropped.
func (s *session) deliver(f *media.Frame) {
	select {
	case s.in <- f:
	default:
		f.Release()
	}
}

// event gives a key or a hook flash to the reader of the session as
// RFC 4733 event packets: one start packet and three end packets with
// the same timestamp.
//
//   - code: the event code: 0-15 for a key, 16 for a flash.
func (s *session) event(code byte) {
	s.ts += 1600
	for i := range 4 {
		f := media.NewFrame(s.Format(), 0)
		f.Event, f.Marker, f.Seq, f.Timestamp = true, i == 0, s.seq, s.ts
		f.Payload = media.Event{Code: code, End: i > 0, Volume: 10, Duration: 800}.Append(f.Payload)
		s.seq++
		s.deliver(f)
	}
}

// playTone plays a tone to the phone until stopTone, for example the
// ringback.
func (s *session) playTone(t tone.Tone) {
	s.stopTone()
	ctx, cancel := context.WithCancel(context.Background())
	s.pmu.Lock()
	s.player = cancel
	s.pmu.Unlock()
	go tone.NewPlayer(rawWriter{s}).Play(ctx, t.Source(), 0)
}

// stopTone stops the tone of playTone.
func (s *session) stopTone() {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if s.player != nil {
		s.player()
		s.player = nil
	}
}

// close ends the session once. It tells if this call ended it.
func (s *session) close() bool {
	ended := false
	s.once.Do(func() {
		ended = true
		s.stopTone()
		s.cancel()
		close(s.done)
	})
	return ended
}

// Hangup ends the call. The line plays a busy or reorder tone to the
// phone if it was the last call.
//
//   - cause: the Q.850 cause; 17 (busy) gives the busy tone.
func (s *session) Hangup(_ context.Context, cause int) error {
	if s.close() {
		s.l.post(endMsg{s: s, cause: cause})
	}
	return nil
}

// rawWriter writes the frames of a tone of the session; it does not
// stop the tone as WriteFrame does.
type rawWriter struct{ s *session }

// Format returns the format of the line.
func (w rawWriter) Format() media.Format { return w.s.Format() }

// ReadFrame is not used.
func (w rawWriter) ReadFrame(context.Context) (*media.Frame, error) {
	return nil, errors.New("fxs: no read")
}

// WriteFrame writes a frame of the tone.
func (w rawWriter) WriteFrame(ctx context.Context, f *media.Frame) error { return w.s.write(ctx, f) }

// inCall is a call that the phone makes (module.Call).
type inCall struct {
	*session
	caller guard.Caller
}

// Caller returns the user of the line, in the context of the line.
func (c *inCall) Caller() guard.Caller { return c.caller }

// Offered returns the G.711 law of the line.
func (c *inCall) Offered() []media.Format { return []media.Format{c.Format()} }

// Ring plays the ringback tone to the phone.
func (c *inCall) Ring(context.Context) error { c.playTone(tone.Ringback); return nil }

// Answer stops the ringback. An analog line has no answer signal.
func (c *inCall) Answer(context.Context) error { c.stopTone(); return nil }

// SetMode sets the mode of the call. A data call (a modem or fax
// machine on the port) gets no key detection and no call waiting.
func (c *inCall) SetMode(m media.Mode) error { c.data.Store(m == media.ModeData); return nil }

// SetFormat accepts only the law of the line.
func (c *inCall) SetFormat(f media.Format) error {
	if f.Codec != c.Format().Codec {
		return fmt.Errorf("fxs: the line uses %v", c.Format().Codec)
	}
	return nil
}

// dialError makes the error of a call that the phone did not answer.
//
//   - ctx: the context of the dial; a deadline gives cause 19 (no
//     answer).
func dialError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &module.DialError{Cause: 19, Text: "fxs: no answer"}
	}
	return &module.DialError{Cause: 16, Text: "fxs: " + ctx.Err().Error()}
}

// ringTimeout is the longest time that a dial rings a phone when its
// context has no deadline.
const ringTimeout = 3 * time.Minute

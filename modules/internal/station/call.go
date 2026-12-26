package station

import (
	"context"
	"fmt"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/service/guard"
)

// Call is one call of a station: a call to the phone (module.Leg) or
// the base of a call from the phone.
type Call struct {
	s         *Station
	id        string
	line      Line
	media     Media
	done      chan struct{} // closed when the call ends
	once      sync.Once
	connected bool // only the station goroutine uses it
}

// newCall makes a call with its audio.
func (s *Station) newCall(l Line) (*Call, error) {
	m, err := s.dev.Media(l)
	if err != nil {
		return nil, err
	}
	return &Call{s: s, id: fmt.Sprintf("%s-%d", s.cfg.ID, l.Ref), line: l, media: m, done: make(chan struct{})}, nil
}

// ID returns the device name and the call reference, for the logs.
func (c *Call) ID() string { return c.id }

// Media returns the audio of the call.
func (c *Call) Media() media.Endpoint { return c.media.Endpoint() }

// Ended is closed when the call ends.
func (c *Call) Ended() <-chan struct{} { return c.done }

// close ends the call once and stops its audio. It tells if this call
// ended it.
func (c *Call) close() bool {
	ended := false
	c.once.Do(func() {
		ended = true
		c.media.Close()
		close(c.done)
	})
	return ended
}

// Hangup ends the call from the far side. The phone shows the end, and
// a busy or reorder tone for a failed call.
//
//   - cause: the Q.850 cause.
func (c *Call) Hangup(_ context.Context, cause int) error {
	if c.close() {
		c.s.post(endMsg{c: c, cause: cause})
	}
	return nil
}

// inCall is a call that the phone makes (module.Call).
type inCall struct {
	*Call
	caller guard.Caller
}

// Caller returns the user of the line.
func (c *inCall) Caller() guard.Caller { return c.caller }

// Offered returns the format of the audio of the phone.
func (c *inCall) Offered() []media.Format { return []media.Format{c.media.Endpoint().Format()} }

// Ring shows the ring of the far end on the phone.
func (c *inCall) Ring(context.Context) error {
	c.s.post(progressMsg{c: c.Call})
	return nil
}

// Answer shows the call as connected and starts the audio.
func (c *inCall) Answer(context.Context) error {
	select {
	case <-c.done:
		return media.ErrClosed
	default:
	}
	c.s.post(progressMsg{c: c.Call, answer: true})
	return nil
}

// SetMode sets the mode of the call: a data call has no comfort noise.
func (c *inCall) SetMode(m media.Mode) error {
	c.media.SetData(m == media.ModeData)
	return nil
}

// SetFormat accepts only the format of the phone.
func (c *inCall) SetFormat(f media.Format) error {
	if have := c.media.Endpoint().Format().Codec; f.Codec != have {
		return fmt.Errorf("station: the phone uses %v", have)
	}
	return nil
}

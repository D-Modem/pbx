package core

import (
	"context"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// SetRecorder sets what gets a record of each call that the dialplan
// routes (the CDR). nil stops the records.
func (d *Dialplan) SetRecorder(r module.CallRecorder) {
	if r == nil {
		d.recorder.Store(nil)
		return
	}
	d.recorder.Store(&r)
}

// Observer gets the start of each call that the dialplan routes. The
// end comes as a call record (SetRecorder).
type Observer interface {
	// CallStarted tells that a route started for a call. It must not
	// block.
	CallStarted(info CallInfo)
}

// SetObserver sets what gets the start of each call. nil stops it.
func (d *Dialplan) SetObserver(o Observer) {
	if o == nil {
		d.observer.Store(nil)
		return
	}
	d.observer.Store(&o)
}

// recordedCall is a call that keeps the data of its record: when it
// was answered, its mode, and the cause of its hangup.
type recordedCall struct {
	module.Call
	notes *module.Notes

	mu       sync.Mutex
	rec      module.CallRecord
	hungUp   bool
	modeData bool
	exten    string // the number of the last route
}

// newRecordedCall starts the record of a call.
//
//   - dest: the number that the caller dialled.
func newRecordedCall(call module.Call, dest string) *recordedCall {
	c := call.Caller()
	return &recordedCall{Call: call, notes: &module.Notes{}, rec: module.CallRecord{
		ID: call.ID(), Src: c.User, Trunk: c.Trunk, Authenticated: c.Authenticated,
		Dst: dest, Started: time.Now(),
	}}
}

// Unwrap returns the call of the channel.
func (c *recordedCall) Unwrap() module.Call { return c.Call }

// route records the context, the app and the number of the route
// that runs now.
func (c *recordedCall) route(context, app, exten string) {
	c.mu.Lock()
	c.rec.Context, c.rec.App, c.exten = context, app, exten
	c.mu.Unlock()
}

// lastExten returns the number of the last route.
func (c *recordedCall) lastExten() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exten
}

// Answer answers the call and records the time of the first answer.
func (c *recordedCall) Answer(ctx context.Context) error {
	err := c.Call.Answer(ctx)
	if err == nil {
		c.mu.Lock()
		if c.rec.Answered.IsZero() {
			c.rec.Answered = time.Now()
		}
		c.mu.Unlock()
	}
	return err
}

// SetMode sets the media mode and records it.
func (c *recordedCall) SetMode(mode media.Mode) error {
	err := c.Call.SetMode(mode)
	if err == nil {
		c.mu.Lock()
		c.modeData = mode == media.ModeData
		c.mu.Unlock()
	}
	return err
}

// Hangup ends the call and records the cause of the first hangup.
func (c *recordedCall) Hangup(ctx context.Context, cause int) error {
	c.mu.Lock()
	if !c.hungUp {
		c.hungUp, c.rec.Cause = true, cause
	}
	c.mu.Unlock()
	return c.Call.Hangup(ctx, cause)
}

// record completes the record at the end of the route.
//
//   - ctx: the context of the route. If it ended, the caller hung up.
func (c *recordedCall) record(ctx context.Context) module.CallRecord {
	c.mu.Lock()
	r := c.rec
	data, hungUp := c.modeData, c.hungUp
	c.mu.Unlock()
	r.Ended = time.Now()
	r.Peer, r.Recording = c.notes.Get()
	r.Account = c.notes.Account()
	qn := c.notes.Queue()
	r.Queue, r.QueueResult, r.QueueWait = qn.Name, qn.Result, qn.Wait
	r.Modem = c.notes.Modem()
	r.Survey = c.notes.Survey()
	if m, ok := module.As[module.MediaReporter](c.Call); ok {
		r.Quality = m.MediaQuality()
	}
	r.PeerQuality = c.notes.PeerQuality()
	r.Mode = "voice"
	if data {
		// A modem or fax call has no voice to score.
		r.Mode = "data"
		r.Quality.MOS, r.PeerQuality.MOS = 0, 0
	}
	if !hungUp {
		r.Cause = CauseNormal // the caller hung up, or the channel ends the call
	}
	r.Disposition = disposition(r)
	return r
}

// disposition returns the disposition of a completed record.
func disposition(r module.CallRecord) string {
	switch {
	case !r.Answered.IsZero():
		return module.DispAnswered
	case r.Cause == 17:
		return module.DispBusy
	case r.Cause == CauseNormal, r.Cause == 18, r.Cause == 19, r.Cause == 20:
		return module.DispNoAnswer
	}
	return module.DispFailed
}

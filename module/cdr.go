package module

import (
	"context"
	"sync"
	"time"
)

// The dispositions of a call record.
const (
	DispAnswered = "answered"  // the call was answered
	DispBusy     = "busy"      // the called user was busy
	DispNoAnswer = "no-answer" // nobody answered, or the caller hung up first
	DispFailed   = "failed"    // the call failed for a different cause
)

// CallRecord is the record of one call through the dialplan (a CDR).
type CallRecord struct {
	ID            string    // the call ID of the channel, for example the SIP Call-ID
	Src           string    // the user or the caller ID
	Trunk         string    // the trunk of an incoming trunk call; empty if not
	Authenticated bool      // the caller is an authenticated user
	Dst           string    // the number that the caller dialled
	Context       string    // the dialplan context of the last route
	App           string    // the app of the last route
	Peer          string    // the target that answered, for example "sip:+15551234567@pstn"; empty if none
	Mode          string    // "voice" or "data"
	Disposition   string    // DispAnswered, DispBusy, DispNoAnswer or DispFailed
	Cause         int       // the Q.850 cause of the hangup; 16 for a normal end
	Recording     string    // the file of the call recording; empty if none
	Started       time.Time // when the dialplan got the call
	Answered      time.Time // when the call was answered; zero if not
	Ended         time.Time // when the call ended
}

// Duration returns the time from the start to the end of the call.
func (r CallRecord) Duration() time.Duration { return r.Ended.Sub(r.Started) }

// Billable returns the time from the answer to the end; 0 if the call
// was not answered.
func (r CallRecord) Billable() time.Duration {
	if r.Answered.IsZero() {
		return 0
	}
	return r.Ended.Sub(r.Answered)
}

// CallRecorder keeps call records, for example in the database.
type CallRecorder interface {
	// RecordCall keeps one record. It must not block for long: the
	// channel waits for it before it frees the call.
	RecordCall(r CallRecord)
}

// Notes are what the apps of a call add to its record. The dialplan
// puts them in the context of the app. All methods are safe for
// concurrent use, and do nothing on a nil *Notes.
type Notes struct {
	mu        sync.Mutex
	peer      string
	recording string
}

// notesKey is the context key of the notes.
type notesKey struct{}

// WithNotes returns a context that holds the notes of a call.
func WithNotes(ctx context.Context, n *Notes) context.Context {
	return context.WithValue(ctx, notesKey{}, n)
}

// NotesFrom returns the notes of the call of ctx, or nil.
func NotesFrom(ctx context.Context) *Notes {
	n, _ := ctx.Value(notesKey{}).(*Notes)
	return n
}

// SetPeer records the target that answered the call.
func (n *Notes) SetPeer(target string) {
	if n != nil {
		n.mu.Lock()
		n.peer = target
		n.mu.Unlock()
	}
}

// SetRecording records the file of the call recording.
func (n *Notes) SetRecording(path string) {
	if n != nil {
		n.mu.Lock()
		n.recording = path
		n.mu.Unlock()
	}
}

// Get returns the peer and the recording.
func (n *Notes) Get() (peer, recording string) {
	if n == nil {
		return "", ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.peer, n.recording
}

// Wrapper is a Call that wraps a different Call, for example to change
// its caller. Use As to find a capability of the wrapped call.
type Wrapper interface {
	Unwrap() Call
}

// LegWrapper is a Call made from an outgoing Leg, for example a call
// that the control API starts.
type LegWrapper interface {
	UnwrapLeg() Leg
}

// As finds the first leg in the chain of wrappers of l that is a T.
//
//   - l: a leg, possibly a Wrapper or a LegWrapper.
func As[T any](l Leg) (T, bool) {
	for l != nil {
		if t, ok := l.(T); ok {
			return t, true
		}
		switch w := l.(type) {
		case Wrapper:
			l = w.Unwrap()
		case LegWrapper:
			l = w.UnwrapLeg()
		default:
			l = nil
		}
	}
	var zero T
	return zero, false
}

// Recorders returns a CallRecorder that gives each record to all of
// rs, in order. nil entries are skipped.
func Recorders(rs ...CallRecorder) CallRecorder {
	var out recorders
	for _, r := range rs {
		if r != nil {
			out = append(out, r)
		}
	}
	return out
}

// recorders is a list of call recorders.
type recorders []CallRecorder

// RecordCall gives the record to each recorder.
func (rs recorders) RecordCall(r CallRecord) {
	for _, x := range rs {
		x.RecordCall(r)
	}
}

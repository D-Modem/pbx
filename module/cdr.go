package module

import (
	"context"
	"errors"
	"slices"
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

// The results of a wait in a call queue (CallRecord.QueueResult).
const (
	QueueAnswered  = "answered"  // a member answered
	QueueAbandoned = "abandoned" // the caller hung up while it waited
	QueueTimeout   = "timeout"   // the wait was over, or the queue had no members; the caller went to the exit
	QueueFull      = "full"      // the queue was full
	QueueCallback  = "callback"  // the caller asked for a callback and hung up
)

// CallRecord is the record of one call through the dialplan (a CDR).
type CallRecord struct {
	ID            string // the call ID of the channel, for example the SIP Call-ID
	Src           string // the user or the caller ID
	Trunk         string // the trunk of an incoming trunk call; empty if not
	Authenticated bool   // the caller is an authenticated user
	Dst           string // the number that the caller dialled
	Context       string // the dialplan context of the last route
	App           string // the app of the last route
	Peer          string // the target that answered, for example "sip:+15551234567@pstn"; empty if none
	Mode          string // "voice" or "data"
	Disposition   string // DispAnswered, DispBusy, DispNoAnswer or DispFailed
	Cause         int    // the Q.850 cause of the hangup; 16 for a normal end
	Recording     string // the file of the call recording; empty if none
	Account       string // the account code of the call (app.pinset); empty if none
	// Queue is the call queue of the call (app.queue); empty if none.
	// QueueResult is how the wait ended (the Queue constants), and
	// QueueWait is the time from the start of the wait to that end.
	Queue       string
	QueueResult string
	QueueWait   time.Duration
	// Quality is what D-PBX got from the caller, and PeerQuality is what
	// it got from the peer that answered. The zero value is not known.
	Quality, PeerQuality MediaQuality
	// Modem is the line report of a modem call (app.modem); the zero
	// value for other calls.
	Modem ModemNote
	// Survey is the post-call survey of a queue call; the zero value
	// if the caller got no survey.
	Survey   SurveyNote
	Started  time.Time // when the dialplan got the call
	Answered time.Time // when the call was answered; zero if not
	Ended    time.Time // when the call ended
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

// MediaQuality is the quality of the media that D-PBX got from one leg
// of a call, at the end of the call.
type MediaQuality struct {
	Received uint64        // the packets received
	Lost     int64         // the packets lost
	Jitter   time.Duration // the interarrival jitter
	MOS      float64       // the estimated mean opinion score, 1 to 4.5; 0 if not known (a data call)
}

// Known tells if the quality has data.
func (q MediaQuality) Known() bool { return q.Received > 0 || q.Lost > 0 }

// LossPercent returns the lost packets in percent of the expected
// packets.
func (q MediaQuality) LossPercent() float64 {
	exp := float64(q.Received) + float64(max(q.Lost, 0))
	if exp == 0 {
		return 0
	}
	return float64(max(q.Lost, 0)) / exp * 100
}

// MediaReporter is a leg that measures the media that it gets, for
// example a SIP leg with RTP.
type MediaReporter interface {
	MediaQuality() MediaQuality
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
	account   string
	peerLeg   Leg
	queue     QueueNote
	modem     ModemNote
	survey    SurveyNote
	rang      []string // the local users whose phones rang
	noWait    bool     // call waiting is off for the caller during this call
	privacy   int      // 0: the setting of the caller; privacyHide or privacyShow for this call
}

// The values of Notes.privacy.
const (
	privacyHide = 1
	privacyShow = 2
)

// QueueNote is the wait of a call in a call queue.
type QueueNote struct {
	Name   string        // the queue
	Result string        // how the wait ended; empty while it runs
	Wait   time.Duration // the time from the start of the wait to its end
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

// SetPeerLeg records the leg that answered, for the quality of its
// media at the end of the call.
func (n *Notes) SetPeerLeg(l Leg) {
	if n != nil {
		n.mu.Lock()
		n.peerLeg = l
		n.mu.Unlock()
	}
}

// PeerQuality returns the media quality of the leg that answered; the
// zero value if there is none or it does not measure.
func (n *Notes) PeerQuality() MediaQuality {
	if n == nil {
		return MediaQuality{}
	}
	n.mu.Lock()
	l := n.peerLeg
	n.mu.Unlock()
	if m, ok := As[MediaReporter](l); ok {
		return m.MediaQuality()
	}
	return MediaQuality{}
}

// AddRang records the local users whose phones rang for the call.
func (n *Notes) AddRang(users ...string) {
	if n != nil && len(users) > 0 {
		n.mu.Lock()
		n.rang = append(n.rang, users...)
		n.mu.Unlock()
	}
}

// Rang returns the local users whose phones rang for the call.
func (n *Notes) Rang() []string {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.rang)
}

// SetNoWait turns call waiting off for the caller during the call
// (feature code *70).
func (n *Notes) SetNoWait() {
	if n != nil {
		n.mu.Lock()
		n.noWait = true
		n.mu.Unlock()
	}
}

// NoWait tells if call waiting is off for the caller during the call.
func (n *Notes) NoWait() bool {
	if n == nil {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.noWait
}

// SetPrivacy hides or shows the caller ID of the caller for this call
// (feature codes *67 and *82), in place of the setting of the caller.
func (n *Notes) SetPrivacy(hide bool) {
	if n != nil {
		n.mu.Lock()
		n.privacy = privacyShow
		if hide {
			n.privacy = privacyHide
		}
		n.mu.Unlock()
	}
}

// Privacy returns the caller ID choice for this call. set is false if
// the call has none.
func (n *Notes) Privacy() (hide, set bool) {
	if n == nil {
		return false, false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.privacy == privacyHide, n.privacy != 0
}

// SetRecording records the file of the call recording.
func (n *Notes) SetRecording(path string) {
	if n != nil {
		n.mu.Lock()
		n.recording = path
		n.mu.Unlock()
	}
}

// SetAccount records the account code of the call, for example from
// a PIN of app.pinset.
func (n *Notes) SetAccount(code string) {
	if n != nil {
		n.mu.Lock()
		n.account = code
		n.mu.Unlock()
	}
}

// Account returns the account code of the call; empty if none.
func (n *Notes) Account() string {
	if n == nil {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.account
}

// SetQueue records the wait of the call in a call queue. A later wait,
// for example in a second queue, replaces it.
func (n *Notes) SetQueue(q QueueNote) {
	if n != nil {
		n.mu.Lock()
		n.queue = q
		n.mu.Unlock()
	}
}

// ModemNote is the line report of a modem call.
type ModemNote struct {
	Modulation  string        // for example "V.32bis"; empty if the modems did not connect
	RxRate      int           // the receive rate in bit/s
	TxRate      int           // the send rate in bit/s
	Protocol    string        // the error correction: "LAPM" or "NONE"
	Compression string        // "V42bis" or "NONE"
	Handshake   time.Duration // the time from the answer to the connect; 0 if no connect
	Reason      string        // how the call ended, for example "NO CARRIER", "hangup" or "no connect"
	BytesIn     int64         // the bytes from the caller's modem to the data side
	BytesOut    int64         // the bytes from the data side to the caller's modem
}

// SurveyNote is the post-call survey of a queue call.
type SurveyNote struct {
	// Scores has one value for each question, in the order of the
	// questions: the key that the caller pressed, or 0 for no answer.
	Scores []int
	// Member is the queue member whose call the survey scores, for
	// example "sip:201".
	Member string
}

// Known tells if the caller got a survey.
func (s SurveyNote) Known() bool { return len(s.Scores) > 0 }

// Mean returns the mean of the answered scores, and false if the
// caller answered no question.
func (s SurveyNote) Mean() (float64, bool) {
	sum, n := 0, 0
	for _, v := range s.Scores {
		if v > 0 {
			sum, n = sum+v, n+1
		}
	}
	if n == 0 {
		return 0, false
	}
	return float64(sum) / float64(n), true
}

// SetSurvey records the post-call survey of the call.
func (n *Notes) SetSurvey(s SurveyNote) {
	if n != nil {
		n.mu.Lock()
		n.survey = s
		n.mu.Unlock()
	}
}

// Survey returns the post-call survey of the call; the zero value if
// none.
func (n *Notes) Survey() SurveyNote {
	if n == nil {
		return SurveyNote{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.survey
}

// Known tells if the note has data: the call was a modem call.
func (m ModemNote) Known() bool { return m.Reason != "" || m.Modulation != "" }

// Connected tells if the modems connected.
func (m ModemNote) Connected() bool { return m.Modulation != "" }

// SetModem records the line report of a modem call.
func (n *Notes) SetModem(m ModemNote) {
	if n != nil {
		n.mu.Lock()
		n.modem = m
		n.mu.Unlock()
	}
}

// Modem returns the line report of a modem call; the zero value if
// none.
func (n *Notes) Modem() ModemNote {
	if n == nil {
		return ModemNote{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.modem
}

// Queue returns the wait of the call in a call queue; the zero value
// if none.
func (n *Notes) Queue() QueueNote {
	if n == nil {
		return QueueNote{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.queue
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

// TeamGoal is the daily target of a team (a call queue) on the
// leaderboard of the wallboard.
type TeamGoal struct {
	// Calls is the answered calls of the team in one day; 0 for no
	// target. The week and the month views multiply it by the days.
	Calls int `json:"calls"`
	// Score is the lowest good mean survey score; 0 for no target.
	Score float64 `json:"score"`
}

// Check returns an error for a negative target.
func (g TeamGoal) Check() error {
	if g.Calls < 0 || g.Score < 0 {
		return errors.New("a goal cannot be negative")
	}
	return nil
}

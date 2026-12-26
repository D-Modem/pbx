package fxs

import (
	"context"
	"errors"
	"time"

	"github.com/D-Modem/pbx/media/callerid"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// The steps of a casJob.
const (
	casAnswer   = iota // the CAS plays, or the line waits for 'A' or 'D'
	casData            // the caller ID or the ADSI message plays
	casAckD            // ADSI: the line waits for 'D', the acknowledgement
	casAckCount        // ADSI: the line waits for the number of messages received
	casAckVoice        // ADSI: the line waits for 'B', the phone is in voice mode again
)

// The times of an ADSI message.
const (
	adsiAckTime   = time.Second
	adsiCountTime = 500 * time.Millisecond
)

// errScreenStopped tells that a call or a hook event stopped a screen.
var errScreenStopped = errors.New("fxs: the screen stopped")

// errScreenNoAck tells that the phone did not acknowledge a screen.
var errScreenNoAck = errors.New("fxs: the phone did not acknowledge the screen")

// errScreenBusy tells that the line could not send a screen now.
var errScreenBusy = errors.New("fxs: the line is busy with another signal")

// casJob is a data signal that starts with a CAS: the phone mutes its
// handset and answers with 'A' (an ADSI phone) or 'D' (a phone that
// shows the caller ID only). Then the line sends the data.
type casJob struct {
	ring   *ringReq   // the caller ID of a waiting call; nil if none
	screen *screenReq // the text of an ADSI screen; nil if none
	step   int
}

// screenReq asks to show text on the ADSI display of the phone.
type screenReq struct {
	s     *session
	lines []string
	reply chan error // gets one result
}

// ShowText shows text on the display of an ADSI phone (module.Screen).
// The call must be the active call of the phone.
func (s *session) ShowText(ctx context.Context, lines []string) error {
	r := &screenReq{s: s, lines: lines, reply: make(chan error, 1)}
	if !s.l.post(r) {
		return module.ErrNoScreen
	}
	select {
	case err := <-r.reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return errScreenStopped
	}
}

// onScreen starts a screen: it mutes the call and plays the CAS. A
// phone that answered a CAS with 'D' before gets no more CAS.
func (l *line) onScreen(r *screenReq) {
	switch {
	case l.adsi < 0:
		r.reply <- module.ErrNoScreen
	case l.state != stCall || l.cur != r.s || l.muted || l.cas != nil:
		r.reply <- errScreenBusy
	default:
		l.cas = &casJob{screen: r}
		l.mute()
		l.playSound(tone.Samples(callerid.CAS()), 0)
	}
}

// casSoundDone handles the end of a sound of a casJob.
func (l *line) casSoundDone() {
	switch l.cas.step {
	case casAnswer:
		// The CAS ended: wait for the key of the phone.
		l.startTimer(tCASAck, casAckTime)
	case casData:
		if l.cas.screen != nil {
			l.cas.step = casAckD
			l.startTimer(tCASAck, adsiAckTime)
			return
		}
		l.casDone(nil)
	}
}

// casKey handles a key of the phone in a casJob.
func (l *line) casKey(k byte) {
	j := l.cas
	switch {
	case j.step == casAnswer && (k == 'A' || k == 'D'):
		l.stopTimer(tCASAck)
		l.adsi = 1
		if k == 'D' {
			l.adsi = -1
		}
		switch {
		case j.ring != nil:
			j.step = casData
			pcm := l.fsk.Modulate(nil, 0, callerid.OffHookMarks, l.callerInfo(j.ring).MDMF())
			l.playSound(tone.Samples(pcm), 0)
		case j.screen != nil && k == 'A':
			j.step = casData
			msg := callerid.ADSI(callerid.TypeADSIDisplay, 1, callerid.ADSIScreen(j.screen.lines, callerid.AlignLeft))
			// ADSI is Bell 202 only. 180 mark bits are the 150 ms of
			// marks before the first message.
			pcm := callerid.Bell202.Modulate(nil, 0, 180, msg)
			l.playSound(tone.Samples(pcm), 0)
		default:
			l.casDone(module.ErrNoScreen)
		}
	case j.step == casAckD && k == 'D':
		j.step = casAckCount
		l.startTimer(tCASAck, adsiCountTime)
	case j.step == casAckCount:
		j.step = casAckVoice
		l.startTimer(tCASAck, adsiAckTime)
	case j.step == casAckVoice && k == 'B':
		l.casDone(nil)
	}
}

// casTimeout handles the end of the time for a key of the phone.
func (l *line) casTimeout() {
	switch l.cas.step {
	case casAnswer:
		// No answer: the phone shows no data off hook.
		l.adsi = -1
		l.casDone(module.ErrNoScreen)
	case casAckD:
		l.casDone(errScreenNoAck)
	default:
		l.casDone(nil)
	}
}

// casDone ends the casJob, if there is one: it gives the result to the
// screen request and gives the audio back to the call.
//
//   - err: the result of a screen.
func (l *line) casDone(err error) {
	if l.cas == nil {
		return
	}
	l.stopTimer(tCASAck)
	if l.cas.screen != nil {
		l.cas.screen.reply <- err
	}
	l.cas = nil
	if l.muted {
		l.unmute()
	}
}

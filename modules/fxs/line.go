package fxs

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/callerid"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/dahdi"
	"github.com/D-Modem/pbx/service/guard"
)

// The states of a line.
const (
	stIdle     = iota // on hook
	stRinging         // on hook, the phone rings
	stDialTone        // off hook: dial tone, then the digits
	stCall            // off hook with one or two calls
	stLockout         // off hook after the end of the calls: busy or reorder tone
)

// The timers of a line.
type timerKind int

const (
	tDigit    timerKind = iota // the time for the next digit
	tCallerID                  // the ring pause for the Type I caller ID
	tCASAck                    // the time for the key of the phone after CAS
	tWaitBeep                  // the second call waiting beep
	tLockout                   // the end of the busy or reorder tone
	tMWI                       // the message waiting data, after on hook
	numTimers
)

// The times of the line signals.
const (
	casAckTime    = 300 * time.Millisecond // GR-30 gives 160 ms; the detector needs about 30 ms
	waitBeepAgain = 10 * time.Second
	lockoutTime   = 30 * time.Second
	mwiDelay      = 2 * time.Second        // after on hook, before the message waiting data
	cidPause      = 500 * time.Millisecond // after the ring burst, before the caller ID
	reopenTime    = 10 * time.Second
)

// cadences are the ring cadences: the usual ring and the distinctive
// rings dr1 to dr5 of Telcordia GR-506.
var cadences = map[string][]time.Duration{
	"":    ms(2000, 4000),
	"dr1": ms(2000, 4000),
	"dr2": ms(800, 400, 800, 4000),
	"dr3": ms(400, 200, 400, 200, 800, 4000),
	"dr4": ms(300, 200, 1000, 200, 300, 4000),
	"dr5": ms(500, 5500),
}

// ms returns times in milliseconds.
func ms(v ...int) []time.Duration {
	out := make([]time.Duration, len(v))
	for i, x := range v {
		out[i] = time.Duration(x) * time.Millisecond
	}
	return out
}

// The messages of the line goroutine.
type (
	// ringReq asks to ring the phone for a call.
	ringReq struct {
		ctx     context.Context
		opts    module.DialOptions
		reply   chan ringResult // gets one result
		session *session        // the call, after the answer
	}
	ringResult struct {
		leg module.Leg
		err error
	}
	cancelMsg struct{ r *ringReq } // the caller of a ringReq gave up
	endMsg    struct {             // a call ended on the far side
		s     *session
		cause int
	}
	keyMsg      struct{ k byte }  // a key of the phone
	mwiMsg      struct{ n int }   // the new voicemail messages of the user
	playDoneMsg struct{ gen int } // a sound of playSound ended
	timerMsg    struct {          // a timer fired
		kind timerKind
		gen  int
	}
)

// line is one analog port and its phone. One goroutine (serve) owns
// the state: the events of the port, the dial requests and the timers
// come to it as messages. The pump goroutine reads the audio.
type line struct {
	cfg         LineConfig
	c           *Channel
	log         *slog.Logger
	user        string
	context     string
	ulaw        bool
	fsk         *callerid.FSK // nil: no caller ID
	mwiFSK      bool
	mwiLamp     bool
	callWaiting bool
	cadence     []time.Duration
	digits      digitMap
	firstDigit  time.Duration
	nextDigit   time.Duration

	port port
	msgs chan any
	quit chan struct{} // closed when run ends

	busy   atomic.Bool             // the line is not idle
	active atomic.Pointer[session] // the session that gets the audio of the phone
	listen atomic.Bool             // the phone is off hook: find its keys
	det    dtmf.Detector           // only the pump uses it

	// The state of serve.
	ctx       context.Context
	state     int
	sessions  []*session // the calls of the phone
	cur       *session   // the call that the phone talks to; nil if none
	muted     bool       // a data signal plays: no session gets the audio
	ringing   *ringReq   // the call that rings the phone, or that waits
	recall    *session   // a held call that rings the phone again
	casWait   *ringReq   // a call waiting caller ID that waits for the key of the phone
	dialled   string
	newMsgs   int
	mwiSent   int // -1: unknown, 0: off, 1: on
	seq       int
	stopSound context.CancelFunc
	soundGen  int
	timers    [numTimers]*time.Timer
	timerGen  [numTimers]int
}

// post gives a message to the line goroutine. It returns false if the
// line stopped.
func (l *line) post(m any) bool {
	select {
	case l.msgs <- m:
		return true
	case <-l.quit:
		return false
	}
}

// dial rings the phone and waits for the answer.
func (l *line) dial(ctx context.Context, opts module.DialOptions) (module.Leg, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ringTimeout)
		defer cancel()
	}
	r := &ringReq{ctx: ctx, opts: opts, reply: make(chan ringResult, 1)}
	if !l.post(r) {
		return nil, &module.DialError{Cause: 38, Text: "fxs: the line is closed"}
	}
	select {
	case res := <-r.reply:
		return res.leg, res.err
	case <-ctx.Done():
		// The line goroutine ends the call if the phone answered just
		// now.
		l.post(cancelMsg{r: r})
		return nil, dialError(ctx)
	}
}

// run opens the port and serves the line until ctx ends. It opens the
// port again 10 seconds after a failure.
func (l *line) run(ctx context.Context) {
	defer close(l.quit)
	l.ctx = ctx
	for ctx.Err() == nil {
		p, err := l.c.open(l.cfg, l.ulaw, l.log)
		if err != nil {
			l.log.Warn("fxs: open the port", "channel", l.cfg.Channel, "err", err)
			l.waitClosed(ctx, reopenTime)
			continue
		}
		l.port = p
		l.serve(ctx)
		p.Close()
		l.waitClosed(ctx, reopenTime)
	}
}

// waitClosed waits while the port is closed. A call to the phone is
// refused; the voicemail count is kept.
func (l *line) waitClosed(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			return
		case <-ctx.Done():
			return
		case m := <-l.msgs:
			switch m := m.(type) {
			case *ringReq:
				m.reply <- ringResult{err: &module.DialError{Cause: 38, Text: "fxs: the port is not open"}}
			case mwiMsg:
				l.newMsgs = m.n
			}
		}
	}
}

// serve runs the line until ctx ends or the port fails.
func (l *line) serve(ctx context.Context) {
	pctx, stopPump := context.WithCancel(ctx)
	pumpErr := make(chan error, 1)
	go func() { pumpErr <- l.pump(pctx) }()
	defer func() {
		stopPump()
		l.reset(38)
	}()
	l.mwiSent = -1
	if l.mwiLamp {
		l.setLamp()
	}
	l.toIdle()
	for {
		select {
		case <-ctx.Done():
			return
		case err := <-pumpErr:
			l.log.Warn("fxs: the port failed", "err", err)
			return
		case ev := <-l.port.Events():
			l.onEvent(ev)
		case m := <-l.msgs:
			l.onMsg(m)
		}
	}
}

// pump reads the audio of the phone. It finds the keys while the phone
// is off hook, and gives the audio to the active session.
func (l *line) pump(ctx context.Context) error {
	pcm := make([]int16, 0, 160)
	for {
		f, err := l.port.ReadFrame(ctx)
		if err != nil {
			return err
		}
		s := l.active.Load()
		if l.listen.Load() && (s == nil || !s.data.Load()) {
			pcm = g711.DecodeTo(pcm[:0], f.Payload, f.Format.Codec)
			l.det.Write(pcm, func(k byte) {
				if s != nil {
					code, _ := media.EventCode(k)
					s.event(code)
				}
				l.post(keyMsg{k: k})
			})
		}
		if s != nil {
			s.deliver(f)
		} else {
			f.Release()
		}
	}
}

// onEvent handles a signal event of the port.
func (l *line) onEvent(ev dahdi.Event) {
	switch ev.Kind {
	case dahdi.EventOffHook:
		switch l.state {
		case stIdle:
			l.startDial()
		case stRinging:
			l.answer()
		}
	case dahdi.EventOnHook:
		switch l.state {
		case stDialTone, stLockout:
			l.toIdle()
		case stCall:
			l.onHook()
		}
	case dahdi.EventFlash:
		if l.state == stCall {
			l.flash()
		}
	case dahdi.EventPulse:
		l.onKey(ev.Digit)
	case dahdi.EventRemoved:
		l.log.Warn("fxs: the port is gone")
	}
}

// onMsg handles a message of the other goroutines.
func (l *line) onMsg(m any) {
	switch m := m.(type) {
	case *ringReq:
		l.onRing(m)
	case cancelMsg:
		l.onCancel(m.r)
	case endMsg:
		l.onEnd(m.s, m.cause)
	case keyMsg:
		l.onKey(m.k)
	case mwiMsg:
		l.newMsgs = m.n
		if l.mwiLamp {
			l.setLamp()
		}
		if l.mwiFSK && l.state == stIdle {
			l.startTimer(tMWI, mwiDelay)
		}
	case playDoneMsg:
		if m.gen == l.soundGen {
			l.onSoundDone()
		}
	case timerMsg:
		if m.gen == l.timerGen[m.kind] {
			l.timers[m.kind] = nil
			l.onTimer(m.kind)
		}
	}
}

// onTimer handles a timer that fired.
func (l *line) onTimer(k timerKind) {
	switch {
	case k == tDigit && l.state == stDialTone:
		if l.dialled == "" {
			l.lockout(0)
		} else {
			l.route()
		}
	case k == tCallerID && l.state == stRinging && l.ringing != nil:
		l.sendCallerID(l.ringing)
	case k == tCASAck && l.casWait != nil:
		l.casWait = nil
		l.unmute()
	case k == tWaitBeep && l.state == stCall && l.ringing != nil && !l.muted:
		l.mute()
		l.playSound(tone.Samples(callerid.SAS()), 0)
	case k == tLockout && l.state == stLockout:
		l.stopPlay()
	case k == tMWI && l.state == stIdle:
		l.sendMWI()
	}
}

// --- Calls from the phone ---

// startDial gives the phone the dial tone. It stutters when the user
// has new voicemail.
func (l *line) startDial() {
	l.state, l.dialled = stDialTone, ""
	l.busy.Store(true)
	l.listen.Store(true)
	src := tone.Dial.Source()
	if l.newMsgs > 0 {
		stutter := tone.Dial
		stutter.On, stutter.Off, stutter.Count = 100*time.Millisecond, 100*time.Millisecond, 10
		src = tone.Concat(stutter.Source(), tone.Dial.Source())
	}
	l.playSound(src, 0)
	l.startTimer(tDigit, l.firstDigit)
}

// onKey handles a key of the phone: a digit of the number, or the
// answer of the phone to a CAS.
func (l *line) onKey(k byte) {
	switch {
	case l.state == stDialTone:
		if l.dialled == "" {
			l.stopPlay()
		}
		if k == '#' && l.dialled != "" {
			l.route()
			return
		}
		l.dialled += string(k)
		// Start at once when no longer number can match the digit
		// map: the number is complete, or no pattern takes it.
		if _, more := l.digits.check(l.dialled); !more {
			l.route()
			return
		}
		l.startTimer(tDigit, l.nextDigit)
	case l.casWait != nil && (k == 'A' || k == 'D'):
		// The phone muted its handset and can show the caller ID.
		r := l.casWait
		l.casWait = nil
		l.stopTimer(tCASAck)
		pcm := l.fsk.Modulate(nil, 0, callerid.OffHookMarks, l.callerInfo(r).MDMF())
		l.playSound(tone.Samples(pcm), 0)
	}
}

// route starts the call of the dialled number in the dialplan.
func (l *line) route() {
	l.stopTimer(tDigit)
	l.stopPlay()
	ctx, r := l.c.routerCtx()
	if r == nil {
		l.lockout(0)
		return
	}
	s, sctx := l.newSession(ctx)
	call := &inCall{session: s, caller: guard.Caller{Authenticated: true, User: l.user,
		Context: l.context, Origin: guard.OriginPremises}}
	l.state = stCall
	l.sessions = append(l.sessions, s)
	l.setActive(s)
	dest := l.dialled
	l.log.Info("fxs: call", "id", s.id, "dest", dest)
	go func() {
		err := r.Route(sctx, call, dest)
		cause := 16
		var de *module.DialError
		switch {
		case errors.As(err, &de):
			cause = de.Cause
		case err != nil && !errors.Is(err, context.Canceled):
			l.log.Info("fxs: call ended", "id", s.id, "dest", dest, "err", err)
			cause = 41
		}
		call.Hangup(context.Background(), cause)
	}()
}

// --- Calls to the phone ---

// onRing handles a call to the phone: it rings an idle phone, or gives
// a call waiting beep to a phone with one voice call.
func (l *line) onRing(r *ringReq) {
	if r.ctx.Err() != nil {
		return
	}
	switch {
	case l.state == stIdle:
		l.startRing(r)
	case l.state == stCall && l.callWaiting && l.ringing == nil && len(l.sessions) == 1 &&
		l.cur != nil && !l.cur.data.Load() && r.opts.Mode != media.ModeData:
		l.ringing = r
		l.mute()
		sound := callerid.SAS()
		if l.fsk != nil {
			sound = append(append(sound, make([]int16, 80)...), callerid.CAS()...)
			l.casWait = r
		}
		l.playSound(tone.Samples(sound), 0)
		l.startTimer(tWaitBeep, waitBeepAgain)
	default:
		r.reply <- ringResult{err: &module.DialError{Cause: 17, Text: "fxs: the line is busy"}}
	}
}

// startRing rings the phone for a call, or for a held call (recall).
func (l *line) startRing(r *ringReq) {
	cad := l.cadence
	if r != nil {
		l.ringing = r
		cad = l.cadenceOf(r.opts.Alert)
	}
	l.stopPlay()
	l.state = stRinging
	l.busy.Store(true)
	l.listen.Store(false)
	if err := l.port.SetCadence(cad); err != nil {
		l.log.Warn("fxs: set the ring cadence", "err", err)
	}
	if err := l.port.Hook(dahdi.HookRing); err != nil {
		l.log.Warn("fxs: ring", "err", err)
	}
	if r != nil && l.fsk != nil {
		l.startTimer(tCallerID, callerIDDelay(cad))
	}
}

// cadenceOf returns the ring cadence of an Alert-Info value: a
// Bellcore-dr1 to Bellcore-dr5 pattern, or the cadence of the line.
func (l *line) cadenceOf(alert string) []time.Duration {
	if _, rest, ok := strings.Cut(alert, "Bellcore-dr"); ok && rest != "" {
		if c, ok := cadences["dr"+rest[:1]]; ok {
			return c
		}
	}
	return l.cadence
}

// callerIDDelay returns when the Type I caller ID starts: 500 ms after
// the ring burst before the longest pause of the cadence.
func callerIDDelay(cad []time.Duration) time.Duration {
	longest := 1
	for i := 3; i < len(cad); i += 2 {
		if cad[i] > cad[longest] {
			longest = i
		}
	}
	var start time.Duration
	for _, d := range cad[:longest] {
		start += d
	}
	return start + cidPause
}

// callerInfo returns the caller ID of a call.
func (l *line) callerInfo(r *ringReq) callerid.Info {
	num := r.opts.From
	if num == "" {
		num = r.opts.Caller.User
	}
	return callerid.Info{Time: time.Now(), Number: num, Name: r.opts.Caller.Name, Private: r.opts.Hide}
}

// sendCallerID plays the Type I caller ID in the ring pause.
func (l *line) sendCallerID(r *ringReq) {
	pcm := l.fsk.Modulate(nil, callerid.SeizureBits, callerid.OnHookMarks, l.callerInfo(r).MDMF())
	if err := l.port.OnHookTransfer(callerid.Duration(len(pcm)) + 200*time.Millisecond); err != nil {
		l.log.Warn("fxs: on hook transfer", "err", err)
	}
	l.playSound(tone.Samples(pcm), 0)
}

// answer connects the phone that went off hook while it rang.
func (l *line) answer() {
	l.stopTimer(tCallerID)
	l.stopPlay()
	l.state = stCall
	l.listen.Store(true)
	if s := l.recall; s != nil {
		l.recall = nil
		l.setActive(s)
		return
	}
	l.connect(l.ringing)
}

// connect makes the session of a ringing or waiting call, makes it
// active and gives it to the caller.
func (l *line) connect(r *ringReq) {
	if r == nil {
		return
	}
	l.ringing = nil
	s, _ := l.newSession(l.ctx)
	s.data.Store(r.opts.Mode == media.ModeData)
	r.session = s
	l.sessions = append(l.sessions, s)
	l.setActive(s)
	r.reply <- ringResult{leg: s}
}

// onCancel handles a caller that stopped a call to the phone.
func (l *line) onCancel(r *ringReq) {
	switch {
	case r.session != nil:
		// The phone answered as the caller gave up.
		l.end(r.session)
	case l.ringing != r:
	case l.state == stRinging:
		l.ringing = nil
		l.stopRing()
		l.afterCalls()
	default:
		// A waiting call.
		l.ringing = nil
		if l.casWait == r {
			l.casWait = nil
		}
		l.stopTimer(tWaitBeep)
	}
}

// stopRing stops the ring and the caller ID.
func (l *line) stopRing() {
	l.stopTimer(tCallerID)
	l.stopPlay()
	if err := l.port.Hook(dahdi.HookRingOff); err != nil {
		l.log.Warn("fxs: stop the ring", "err", err)
	}
}

// --- Calls in progress ---

// flash handles a hook flash in a call: it takes the waiting call, or
// changes between two calls. With one call, the far end gets the flash
// as an RFC 4733 event.
func (l *line) flash() {
	switch {
	case l.ringing != nil:
		l.stopTimer(tWaitBeep)
		l.stopTimer(tCASAck)
		l.casWait = nil
		l.stopPlay()
		l.muted = false
		l.connect(l.ringing)
	case len(l.sessions) == 2:
		other := l.sessions[0]
		if other == l.cur {
			other = l.sessions[1]
		}
		l.setActive(other)
	case l.cur != nil:
		l.cur.event(eventFlash)
	}
}

// onHook handles a phone that went on hook in a call. The active call
// ends. A waiting call or a held call then rings the phone.
func (l *line) onHook() {
	if l.cur != nil {
		l.end(l.cur)
	}
	l.listen.Store(false)
	l.stopPlay()
	l.muted, l.casWait = false, nil
	l.stopTimer(tWaitBeep)
	l.stopTimer(tCASAck)
	switch {
	case l.ringing != nil:
		l.startRing(l.ringing)
	case len(l.sessions) > 0:
		l.recall = l.sessions[0]
		l.setActive(nil)
		l.startRing(nil)
	default:
		l.toIdle()
	}
}

// end ends a session from the side of the phone.
func (l *line) end(s *session) {
	s.close()
	l.drop(s)
}

// drop removes a session from the line.
func (l *line) drop(s *session) {
	l.sessions = slices.DeleteFunc(l.sessions, func(x *session) bool { return x == s })
	if l.cur == s {
		l.setActive(nil)
	}
}

// onEnd handles a call that the far end or the dialplan ended.
func (l *line) onEnd(s *session, cause int) {
	if !slices.Contains(l.sessions, s) {
		return
	}
	l.drop(s)
	switch {
	case l.recall == s:
		l.recall = nil
		l.stopRing()
		l.afterCalls()
	case l.state == stCall && len(l.sessions) == 0 && l.ringing == nil:
		l.lockout(cause)
	}
}

// afterCalls goes back to idle, or rings the phone for a held call.
func (l *line) afterCalls() {
	if len(l.sessions) > 0 {
		l.recall = l.sessions[0]
		l.startRing(nil)
		return
	}
	l.toIdle()
}

// lockout ends the calls of a phone that is off hook: a short break of
// the loop current tells the far end disconnect to the phone, then the
// busy tone (cause 17) or the reorder tone plays until on hook.
func (l *line) lockout(cause int) {
	l.stopTimer(tDigit)
	l.state = stLockout
	l.listen.Store(false)
	if err := l.port.Hook(dahdi.HookOnHook); err != nil {
		l.log.Warn("fxs: disconnect", "err", err)
	}
	t := tone.Reorder
	if cause == 17 {
		t = tone.Busy
	}
	l.playSound(t.Source(), 0)
	l.startTimer(tLockout, lockoutTime)
}

// toIdle makes the line idle and sends a changed message waiting
// state.
func (l *line) toIdle() {
	l.stopPlay()
	for k := range l.timers {
		l.stopTimer(timerKind(k))
	}
	l.state, l.dialled = stIdle, ""
	l.setActive(nil)
	l.muted = false
	l.busy.Store(false)
	l.listen.Store(false)
	if l.mwiFSK && l.mwiSent != min(l.newMsgs, 1) {
		l.startTimer(tMWI, mwiDelay)
	}
}

// reset ends all the calls when the port closes.
//
//   - cause: the Q.850 cause for the callers.
func (l *line) reset(cause int) {
	for _, s := range l.sessions {
		s.close()
	}
	l.sessions, l.recall, l.casWait = nil, nil, nil
	if l.ringing != nil {
		l.ringing.reply <- ringResult{err: &module.DialError{Cause: cause, Text: "fxs: the port closed"}}
		l.ringing = nil
	}
	l.toIdle()
	for k := range l.timers {
		l.stopTimer(timerKind(k))
	}
}

// --- Audio routing ---

// setActive makes a session the call that the phone talks to.
func (l *line) setActive(s *session) {
	l.cur = s
	if !l.muted {
		l.active.Store(s)
	}
}

// mute stops the audio between the phone and its call while a signal
// plays to the phone.
func (l *line) mute() {
	l.muted = true
	l.active.Store(nil)
}

// unmute gives the audio back to the call.
func (l *line) unmute() {
	l.muted = false
	l.active.Store(l.cur)
}

// onSoundDone handles the end of a sound of playSound.
func (l *line) onSoundDone() {
	l.stopPlay()
	switch {
	case l.casWait != nil:
		// The CAS ended: wait for the key of the phone.
		l.startTimer(tCASAck, casAckTime)
	case l.muted:
		l.unmute()
	}
}

// playSound plays a sound of the line to the phone: a tone or a data
// signal. It stops the sound before it. A sound that ends tells the
// line goroutine.
//
//   - d: the longest time; 0 for the whole sound.
func (l *line) playSound(src tone.Source, d time.Duration) {
	l.stopPlay()
	ctx, cancel := context.WithCancel(l.ctx)
	l.stopSound = cancel
	l.soundGen++
	gen := l.soundGen
	go func() {
		if tone.NewPlayer(l.port).Play(ctx, src, d) == nil {
			l.post(playDoneMsg{gen: gen})
		}
	}()
}

// stopPlay stops the sound of playSound.
func (l *line) stopPlay() {
	if l.stopSound != nil {
		l.stopSound()
		l.stopSound = nil
		l.soundGen++
	}
}

// --- Message waiting ---

// setLamp sets the message waiting lamp of the port.
func (l *line) setLamp() {
	if err := l.port.SetVMWI(l.newMsgs); err != nil {
		l.log.Warn("fxs: message waiting lamp", "err", err)
	}
}

// sendMWI sends the message waiting data to the idle phone.
func (l *line) sendMWI() {
	on := l.newMsgs > 0
	pcm := l.fskOrBell().Modulate(nil, callerid.SeizureBits, callerid.OnHookMarks, callerid.MWI(on))
	if err := l.port.OnHookTransfer(callerid.Duration(len(pcm)) + 200*time.Millisecond); err != nil {
		l.log.Warn("fxs: on hook transfer", "err", err)
	}
	l.mwiSent = min(l.newMsgs, 1)
	l.playSound(tone.Samples(pcm), 0)
}

// fskOrBell returns the FSK of the line, or Bell 202 for a line with
// no caller ID.
func (l *line) fskOrBell() callerid.FSK {
	if l.fsk != nil {
		return *l.fsk
	}
	return callerid.Bell202
}

// --- Timers ---

// startTimer starts or restarts a timer of the line.
func (l *line) startTimer(k timerKind, d time.Duration) {
	l.stopTimer(k)
	l.timerGen[k]++
	gen := l.timerGen[k]
	l.timers[k] = time.AfterFunc(d, func() { l.post(timerMsg{kind: k, gen: gen}) })
}

// stopTimer stops a timer of the line. A message of the timer that is
// already queued is ignored.
func (l *line) stopTimer(k timerKind) {
	if l.timers[k] != nil {
		l.timers[k].Stop()
		l.timers[k] = nil
	}
	l.timerGen[k]++
}

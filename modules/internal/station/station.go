// Package station is the call logic of a phone that sends its hook and
// its keys one at a time, and that gets its tones and its ring from
// D-PBX: an SCCP phone (channel.sccp), a UNISTIM phone
// (channel.unistim) or a line of an MGCP gateway (channel.mgcp). The channel gives the signals of its protocol (a
// Device); the station gives the dial tone, collects the digits with
// the digit map, routes the number, rings the phone for a call, and
// connects the audio.
//
// One goroutine (Run) owns the state of a station. The events of the
// phone, the calls from Dial and the timers come to it as messages.
package station

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/internal/digitmap"
	"github.com/D-Modem/pbx/service/guard"
)

// Line is a line of the phone and a call on it: the line number (from
// 1) and the call reference.
type Line struct {
	Instance uint32
	Ref      uint32
}

// Party is a name and a number, for the display of the phone.
type Party struct{ Name, Number string }

// Tone is a tone that the phone plays after a call ended.
type Tone int

// The tones after a call.
const (
	NoTone Tone = iota
	BusyTone
	ReorderTone
)

// Device gives the signals of the protocol of the phone. The station
// calls it from its goroutine, one call at a time, except Media.
type Device interface {
	// DialTone shows that the phone is off hook and plays the dial
	// tone.
	DialTone(l Line)
	// Digits stops the dial tone after the first digit.
	Digits(l Line)
	// Proceed shows the number of a call that the phone makes.
	Proceed(l Line, from, to Party)
	// RingOut shows that the far end rings, with the ringback tone.
	RingOut(l Line)
	// Connected shows that the call connected, and stops the tones.
	Connected(l Line)
	// RingIn rings the phone for a call, with the caller ID.
	RingIn(l Line, from, to Party)
	// Answered stops the ring when the phone answers.
	Answered(l Line)
	// Dead shows that the call ended while the phone is off hook, with
	// a tone.
	Dead(l Line, t Tone)
	// Idle returns the phone to on hook with no call.
	Idle(l Line)
	// Media makes the audio of a call. Open starts it after the
	// answer, Close stops it at the end.
	Media(l Line) (Media, error)
}

// Media is the audio of one call.
type Media interface {
	// Endpoint returns the audio of the call.
	Endpoint() media.Endpoint
	// Open starts the audio between the phone and D-PBX.
	Open()
	// Close stops the audio and frees its resources.
	Close()
	// Key gives a key of the phone in the call to the reader of the
	// audio, as a DTMF event.
	Key(d byte)
	// SetData turns comfort noise off for a modem or fax call.
	SetData(on bool)
}

// LineConfig is a line of the phone.
type LineConfig struct {
	User  string // the local user, for example "201"
	Label string // the name of the line; default User
}

// label returns the label of a line.
func (l LineConfig) label() string {
	if l.Label != "" {
		return l.Label
	}
	return l.User
}

// Config is the configuration of a station.
type Config struct {
	ID         string // the device name, for the IDs of the calls
	Lines      []LineConfig
	Context    string // the dialplan context of the calls of the phone
	Digits     digitmap.Map
	FirstDigit time.Duration
	NextDigit  time.Duration
	Addr       func() guard.Caller // optional: more caller data, for example the address
	// Router returns the context and the router of the channel; nil
	// while the channel does not run.
	Router func() (context.Context, module.Router)
	// NextRef returns a new call reference.
	NextRef func() uint32
	Log     *slog.Logger
}

// The states of a station.
const (
	stIdle    = iota // on hook, no call
	stDialing        // off hook: dial tone and digits
	stCall           // a call that the phone makes or that it answered
	stRinging        // a call rings the phone
	stDead           // off hook after a call ended: the phone waits for on hook
)

// The messages of the station goroutine.
type (
	// offHook: the handset, the speaker key, a line key or New Call.
	offHook struct{ inst uint32 }
	// onHook: the handset goes down, or End Call.
	onHook struct{}
	// digit: a key of the keypad.
	digit struct{ d byte }
	// send: "#" or the Dial soft key.
	send struct{}
	// backspace removes the last digit.
	backspace struct{}
	// dialNumber calls a number: redial or a speed dial.
	dialNumber struct {
		inst   uint32
		number string // empty: the last number
	}
	// answerKey: the Answer soft key.
	answerKey struct{}
	// endKey: the End Call soft key.
	endKey struct{}
	// ringReq is a call to the phone from Dial.
	ringReq struct {
		ctx    context.Context
		inst   uint32
		opts   module.DialOptions
		result chan ringResult
	}
	// ringResult is the end of a ringReq: the answered call, or why not.
	ringResult struct {
		call *Call
		err  error
	}
	// cancelMsg tells that the caller of a ringReq stopped.
	cancelMsg struct{ r *ringReq }
	// endMsg tells that the far side ended a call.
	endMsg struct {
		c     *Call
		cause int
	}
	// progressMsg: the far end rings (ring) or answered.
	progressMsg struct {
		c      *Call
		answer bool
	}
	// digitTimer tells that the digit time ended.
	digitTimer struct{ gen int }
	// syncMsg is closed when the station handled the messages before it.
	syncMsg chan struct{}
)

// Station is the call logic of one phone.
type Station struct {
	cfg  Config
	dev  Device
	msgs chan any
	quit chan struct{} // closed when Run ends
	busy atomic.Bool   // the phone has a call or dials

	// The state of Run.
	state    int
	call     *Call    // the current call; nil if none
	ringing  *ringReq // the call that rings the phone
	line     Line     // the line of the current call or of the dialling
	dialled  string
	redial   string
	timer    *time.Timer
	timerGen int
}

// New makes a station. Run starts it.
func New(cfg Config, dev Device) *Station {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Station{cfg: cfg, dev: dev, msgs: make(chan any, 64), quit: make(chan struct{})}
}

// Run handles the messages of the station until ctx ends. At the end,
// it ends the calls of the phone.
func (s *Station) Run(ctx context.Context) {
	defer close(s.quit)
	defer s.shutdown()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-s.msgs:
			s.handle(m)
		}
	}
}

// Done is closed when Run ends.
func (s *Station) Done() <-chan struct{} { return s.quit }

// Busy tells if the phone has a call or dials.
func (s *Station) Busy() bool { return s.busy.Load() }

// post gives a message to the station goroutine. It returns false if
// the station ended.
func (s *Station) post(m any) bool {
	select {
	case s.msgs <- m:
		return true
	case <-s.quit:
		return false
	}
}

// OffHook tells that the phone went off hook: the handset, the speaker
// key, a line key or the New Call soft key. It answers a call that
// rings, or gives the dial tone.
//
//   - inst: the line; 0 for the first line.
func (s *Station) OffHook(inst uint32) { s.post(offHook{inst}) }

// OnHook tells that the phone went on hook. It ends the call.
func (s *Station) OnHook() { s.post(onHook{}) }

// Digit gives a key of the keypad: '0'-'9', '*' or '#'.
func (s *Station) Digit(d byte) { s.post(digit{d}) }

// Send starts the call of the dialled number at once (the Dial soft
// key).
func (s *Station) Send() { s.post(send{}) }

// Backspace removes the last dialled digit.
func (s *Station) Backspace() { s.post(backspace{}) }

// Redial calls the last number again.
//
//   - inst: the line; 0 for the first line.
func (s *Station) Redial(inst uint32) { s.post(dialNumber{inst: inst}) }

// DialNumber calls a number, for example a speed dial.
func (s *Station) DialNumber(inst uint32, number string) {
	if number != "" {
		s.post(dialNumber{inst, number})
	}
}

// AnswerKey answers the call that rings (the Answer soft key).
func (s *Station) AnswerKey() { s.post(answerKey{}) }

// EndKey ends the call, or refuses the call that rings (the End Call
// soft key).
func (s *Station) EndKey() { s.post(endKey{}) }

// Sync returns when the station handled the events that came before,
// or when the station ended.
func (s *Station) Sync() {
	ch := make(syncMsg)
	if s.post(ch) {
		select {
		case <-ch:
		case <-s.quit:
		}
	}
}

// handle runs one message of the station goroutine.
func (s *Station) handle(m any) {
	switch m := m.(type) {
	case syncMsg:
		close(m)
	case offHook:
		s.offHook(m.inst)
	case onHook:
		if s.state != stRinging {
			s.hangUp()
		}
	case digit:
		s.onDigit(m.d)
	case send:
		if s.state == stDialing && s.dialled != "" {
			s.route()
		}
	case backspace:
		if s.state == stDialing && s.dialled != "" {
			s.dialled = s.dialled[:len(s.dialled)-1]
			s.startTimer(s.cfg.NextDigit)
		}
	case dialNumber:
		s.dialNumber(m.inst, m.number)
	case answerKey:
		if s.state == stRinging {
			s.answer()
		}
	case endKey:
		if s.state == stRinging {
			s.decline()
		} else {
			s.hangUp()
		}
	case *ringReq:
		s.onRing(m)
	case cancelMsg:
		s.onCancel(m.r)
	case endMsg:
		s.onEnd(m.c, m.cause)
	case progressMsg:
		if s.call == m.c && s.state == stCall {
			if m.answer {
				s.connect(m.c)
			} else {
				s.dev.RingOut(m.c.line)
			}
		}
	case digitTimer:
		if m.gen == s.timerGen && s.state == stDialing {
			if s.dialled == "" {
				s.toDead(ReorderTone)
			} else {
				s.route()
			}
		}
	}
}

// shutdown ends the calls of a station that stops.
func (s *Station) shutdown() {
	s.stopTimer()
	lost := &module.DialError{Cause: 20, Text: "the phone is lost"}
	if s.ringing != nil {
		s.ringing.result <- ringResult{err: lost}
		s.ringing = nil
	}
	if s.call != nil {
		s.call.close()
		s.call = nil
	}
	s.busy.Store(false)
	// Answer the requests that wait in the queue.
	for {
		select {
		case m := <-s.msgs:
			if r, ok := m.(*ringReq); ok {
				r.result <- ringResult{err: lost}
			}
		default:
			return
		}
	}
}

// lineOr returns a line number, or line 1 for 0 or an unknown line.
func (s *Station) lineOr(inst uint32) uint32 {
	if inst < 1 || int(inst) > len(s.cfg.Lines) {
		return 1
	}
	return inst
}

// offHook answers a call that rings, or gives the dial tone.
func (s *Station) offHook(inst uint32) {
	switch s.state {
	case stRinging:
		s.answer()
	case stIdle:
		s.state = stDialing
		s.busy.Store(true)
		s.line, s.dialled = Line{Instance: s.lineOr(inst), Ref: s.cfg.NextRef()}, ""
		s.dev.DialTone(s.line)
		s.startTimer(s.cfg.FirstDigit)
	}
}

// hangUp ends the call or the dialling of the phone.
func (s *Station) hangUp() {
	if s.state == stIdle {
		return
	}
	if s.call != nil {
		s.call.close()
		s.call = nil
	}
	s.toIdle()
}

// onDigit handles a key of the keypad: a digit of the number, or a
// DTMF key in a call.
func (s *Station) onDigit(d byte) {
	switch s.state {
	case stDialing:
		if d == '#' && s.dialled != "" {
			s.route()
			return
		}
		if s.dialled == "" {
			s.dev.Digits(s.line)
		}
		s.dialled += string(d)
		// Start at once when no longer number can match the digit map.
		if _, more := s.cfg.Digits.Check(s.dialled); !more {
			s.route()
			return
		}
		s.startTimer(s.cfg.NextDigit)
	case stCall:
		s.call.media.Key(d)
	}
}

// dialNumber calls a number from on hook or from the dial tone.
//
//   - number: the number; empty for the last number.
func (s *Station) dialNumber(inst uint32, number string) {
	if number == "" {
		number = s.redial
	}
	if number == "" {
		return
	}
	if s.state == stIdle {
		s.offHook(inst)
	}
	if s.state == stDialing && s.dialled == "" {
		s.dev.Digits(s.line)
		s.dialled = number
		s.route()
	}
}

// route starts the call of the dialled number in the dialplan.
func (s *Station) route() {
	s.stopTimer()
	var ctx context.Context
	var r module.Router
	if s.cfg.Router != nil {
		ctx, r = s.cfg.Router()
	}
	if r == nil {
		s.toDead(ReorderTone)
		return
	}
	dest := s.dialled
	s.redial = dest
	c, err := s.newCall(s.line)
	if err != nil {
		s.cfg.Log.Warn("station: no audio for the call", "err", err)
		s.toDead(ReorderTone)
		return
	}
	s.call, s.state = c, stCall
	lc := s.cfg.Lines[s.line.Instance-1]
	s.dev.Proceed(c.line, Party{Name: lc.label(), Number: lc.User}, Party{Number: dest})
	call := &inCall{Call: c, caller: s.caller(lc)}
	s.cfg.Log.Info("station: call", "id", c.id, "dest", dest)
	go func() {
		err := r.Route(ctx, call, dest)
		cause := 16
		var de *module.DialError
		switch {
		case errors.As(err, &de):
			cause = de.Cause
		case err != nil && !errors.Is(err, context.Canceled):
			s.cfg.Log.Info("station: call ended", "id", c.id, "dest", dest, "err", err)
			cause = 41
		}
		c.Hangup(context.Background(), cause)
	}()
}

// caller returns the caller of the calls of a line.
func (s *Station) caller(lc LineConfig) guard.Caller {
	var g guard.Caller
	if s.cfg.Addr != nil {
		g = s.cfg.Addr()
	}
	g.Authenticated, g.User, g.Name, g.Context, g.Origin = true, lc.User, lc.label(), s.cfg.Context, guard.OriginPremises
	return g
}

// onRing handles a call to the phone: it rings an idle phone.
func (s *Station) onRing(r *ringReq) {
	if r.ctx.Err() != nil {
		r.result <- ringResult{err: dialError(r.ctx)}
		return
	}
	if s.state != stIdle {
		r.result <- ringResult{err: &module.DialError{Cause: 17, Text: "the phone is busy"}}
		return
	}
	l := Line{Instance: r.inst, Ref: s.cfg.NextRef()}
	c, err := s.newCall(l)
	if err != nil {
		r.result <- ringResult{err: &module.DialError{Cause: 34, Text: "no audio for the call: " + err.Error()}}
		return
	}
	s.state, s.ringing, s.call, s.line = stRinging, r, c, l
	s.busy.Store(true)
	lc := s.cfg.Lines[r.inst-1]
	from := Party{Name: r.opts.Caller.Name, Number: r.opts.From}
	if r.opts.Hide {
		from = Party{Name: "Private"}
	}
	s.dev.RingIn(l, from, Party{Name: lc.label(), Number: lc.User})
	go func() {
		select {
		case <-r.ctx.Done():
			s.post(cancelMsg{r})
		case <-s.quit:
		case <-c.done:
		}
	}()
}

// answer connects the call that rings the phone.
func (s *Station) answer() {
	r, c := s.ringing, s.call
	s.ringing, s.state = nil, stCall
	s.dev.Answered(c.line)
	s.connect(c)
	r.result <- ringResult{call: c}
}

// decline refuses the call that rings the phone: the caller gets busy.
func (s *Station) decline() {
	r, c := s.ringing, s.call
	s.ringing, s.call = nil, nil
	c.close()
	s.toIdle()
	r.result <- ringResult{err: &module.DialError{Cause: 17, Text: "declined", Declined: true}}
}

// onCancel stops the ring of a call whose caller stopped.
func (s *Station) onCancel(r *ringReq) {
	if s.ringing != r {
		return
	}
	c := s.call
	s.ringing, s.call = nil, nil
	c.close()
	s.toIdle()
	r.result <- ringResult{err: dialError(r.ctx)}
}

// connect shows a call as connected and starts its audio, once.
func (s *Station) connect(c *Call) {
	if c.connected {
		return
	}
	c.connected = true
	s.dev.Connected(c.line)
	c.media.Open()
}

// onEnd handles the end of a call from the far side.
func (s *Station) onEnd(c *Call, cause int) {
	if s.call != c {
		return
	}
	s.call = nil
	if s.ringing != nil {
		s.ringing = nil
		s.toIdle()
		return
	}
	t := ReorderTone
	switch cause {
	case 16, 31:
		t = NoTone
	case 17:
		t = BusyTone
	}
	s.toDead(t)
}

// toDead keeps the phone off hook with no call, with a tone, until the
// user hangs up.
func (s *Station) toDead(t Tone) {
	s.stopTimer()
	s.state = stDead
	s.dev.Dead(s.line, t)
}

// toIdle returns the phone to on hook with no call.
func (s *Station) toIdle() {
	s.stopTimer()
	s.state, s.dialled = stIdle, ""
	s.busy.Store(false)
	s.dev.Idle(s.line)
}

// startTimer starts the digit timer.
func (s *Station) startTimer(d time.Duration) {
	s.stopTimer()
	gen := s.timerGen
	s.timer = time.AfterFunc(d, func() { s.post(digitTimer{gen}) })
}

// stopTimer stops the digit timer. A late message of the old timer has
// an old generation and does nothing.
func (s *Station) stopTimer() {
	s.timerGen++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

// Dial rings a line of the phone and returns when the phone answers. A
// phone with a call is busy (cause 17).
//
//   - inst: the line, from 1.
func (s *Station) Dial(ctx context.Context, inst uint32, opts module.DialOptions) (module.Leg, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ringTimeout)
		defer cancel()
	}
	lost := &module.DialError{Cause: 20, Text: "the phone is lost"}
	r := &ringReq{ctx: ctx, inst: s.lineOr(inst), opts: opts, result: make(chan ringResult, 1)}
	if !s.post(r) {
		return nil, lost
	}
	select {
	case res := <-r.result:
		if res.err != nil {
			return nil, res.err
		}
		return res.call, nil
	case <-s.quit:
		return nil, lost
	}
}

// dialError makes the error of a call that the phone did not answer.
func dialError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &module.DialError{Cause: 19, Text: "no answer"}
	}
	return &module.DialError{Cause: 16, Text: "canceled"}
}

// ringTimeout is the longest time that a dial rings a phone when its
// context has no deadline.
const ringTimeout = 3 * time.Minute

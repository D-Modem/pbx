package dial

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/cn"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/record"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// side is one end of a bridge: the incoming call, a leg that answered,
// a call that picked up, or a leg that another bridge lent.
type side struct {
	leg   module.Leg
	xfers <-chan module.Transfer // nil if the far end cannot transfer
	by    guard.Caller           // the user that can transfer
	ended <-chan struct{}        // closes when the far end hangs up; nil if unknown. The bridge
	// waits for the end of the media, so that the last frames still go
	// through; ended only stops the route of a blind transfer.
	release func() // gives a lent or picked leg back; nil: hang it up
	once    sync.Once
	fax     module.FaxRelay // nil if the leg cannot change to T.38
}

// newSide makes a side of a leg.
//
//   - release: for a leg that is not ours, gives it back at the end;
//     nil hangs the leg up at the end.
func newSide(leg module.Leg, release func()) *side {
	s := &side{leg: leg, release: release}
	if t, ok := module.As[module.Transferable](leg); ok {
		s.xfers, s.by, s.ended = t.Transfers(), t.Transferrer(), t.Ended()
	}
	s.fax, _ = module.As[module.FaxRelay](leg)
	return s
}

// end hangs the leg up, or gives it back. It runs once.
func (s *side) end(ctx context.Context) {
	s.once.Do(func() {
		if s.release != nil {
			s.release()
		} else {
			s.leg.Hangup(context.WithoutCancel(ctx), core.CauseNormal)
		}
	})
}

// bridge answers the call with the codec of the peer and connects the
// two until one side hangs up. The sides can transfer the call.
//
//   - call: the incoming call.
//   - p: the peer that answered.
func (a *App) bridge(ctx context.Context, call module.Call, p peer, opts options) error {
	far := p.side()
	if f, ok := answerFormat(call, far.leg); ok {
		if err := call.SetFormat(f); err != nil {
			far.end(ctx)
			return err
		}
	} else if opts.mode == media.ModeData {
		far.end(ctx)
		return errors.New("dial: the two legs have no common codec for data")
	}
	acceptVideo(call, far.leg)
	acceptRTT(call, far.leg, opts.tty)
	if err := call.Answer(ctx); err != nil {
		far.end(ctx)
		return err
	}
	return a.connect(ctx, newSide(call, nil), far, opts)
}

// answerFormat returns the format to answer the call with, so that
// the bridge needs no conversion: the network codec of the far leg if
// the caller offered it (for example G.722 to G.722), else the G.711
// format of the far leg if the caller offered it. ok is false if the
// caller offered neither: the call then answers with its own choice,
// and the bridge converts through G.711.
func answerFormat(call module.Call, far module.Leg) (f media.Format, ok bool) {
	want := []media.Format{far.Media().Format()}
	if n, ok := module.As[module.NativeMedia](far); ok && n.NativeMedia() != nil {
		want = append([]media.Format{n.NativeMedia().Format()}, want...)
	}
	offered := call.Offered()
	for _, w := range want {
		for _, o := range offered {
			if o.Codec == w.Codec {
				return w, true
			}
		}
	}
	return media.Format{}, false
}

// native returns the network endpoints of two sides that have the same
// codec that is not G.711, for a bridge that sends the packets with no
// conversion. ok is false if the sides need G.711.
func native(a, b module.Leg) (na, nb media.Endpoint, ok bool) {
	x, okA := module.As[module.NativeMedia](a)
	y, okB := module.As[module.NativeMedia](b)
	if !okA || !okB {
		return nil, nil, false
	}
	na, nb = x.NativeMedia(), y.NativeMedia()
	if na == nil || nb == nil {
		return nil, nil, false
	}
	c := na.Format().Codec
	if c != nb.Format().Codec || c.IsG711() || c == media.CodecClearmode {
		return nil, nil, false
	}
	return na, nb, true
}

// takeReq asks a session to lend one of its sides.
type takeReq struct {
	from int              // the side that the taker replaces; the other side is lent
	by   string           // the user that takes
	resp chan module.Lent // gets the lent leg; closed if the session refuses
}

// session is a running bridge of two sides.
type session struct {
	a     *App
	opts  options
	sides [2]*side // sides[0] is the incoming call until a transfer replaces it
	near  bool     // sides[0] is still the incoming call of the app
	takes chan takeReq
	done  chan struct{}    // closed when the session ends
	rec   *record.Recorder // records the bridge; nil if not
	// srs sends the bridge to the recording server; nil if not.
	srs module.RecordingSession
	// recKeys gets a value when a user presses the record keys; nil
	// without the option "reckeys".
	recKeys chan struct{}
	// Supervisors (app.spy): the requests, the supervisors, and if
	// run connects the two sides with no conversion now.
	spies  chan spyReq
	mon    monitor
	native atomic.Bool
	fax    *faxWatch // finds a fax caller; nil for none
	// gate is the TTY gateway of the real-time text (rtt.go); nil for
	// none.
	gate atomic.Pointer[ttyGate]
	// The talk limit (options.talk): warn fires a minute before the
	// end, and limit at the end. nil without a limit.
	warn, limit <-chan time.Time
}

// talkWarn is the time before the end of the talk limit when the
// caller hears a beep.
const talkWarn = time.Minute

// connect bridges two sides until the call ends. A phone can transfer
// the call: blind, to a number, or attended, to the far side of its
// other call. Another session can take a side for an attended transfer.
//
// It returns a *module.Goto when the incoming call goes to a new
// number after a blind transfer.
//
//   - near: the side of the incoming call. Its context is ctx.
//   - far: the other side.
func (a *App) connect(ctx context.Context, near, far *side, opts options) (err error) {
	s := &session{a: a, opts: opts, sides: [2]*side{near, far}, near: true,
		takes: make(chan takeReq), spies: make(chan spyReq), done: make(chan struct{})}
	defer close(s.done)
	if opts.mode == media.ModeVoice {
		s.fax = newFaxWatch(a.cfg.Fax)
	}
	if opts.recKeys != recKeysNone {
		s.recKeys = make(chan struct{}, 1)
	}
	if opts.rec {
		s.rec = a.startRecording(ctx, near, near.leg.Media().Format().Rate)
	}
	if (opts.siprec || a.cfg.SIPREC) && a.recorder != nil {
		s.srs = a.startSIPREC(ctx, near)
	}
	defer func() {
		if s.srs != nil {
			s.srs.Close()
		}
		if s.rec == nil {
			return
		}
		if err := s.rec.Close(); err != nil {
			a.log.Error("dial: recording", "file", s.rec.Name(), "err", err)
		}
	}()
	// The legs can outlive the incoming call after a transfer, so the
	// media runs on a context that the end of the call does not stop.
	base := context.WithoutCancel(ctx)
	withdraw := s.offer()
	defer func() {
		withdraw()
		for _, sd := range s.sides {
			if sd != nil {
				sd.end(base)
			}
		}
	}()

	if opts.talk > 0 {
		lt := time.NewTimer(opts.talk)
		defer lt.Stop()
		s.limit = lt.C
		if opts.talk > 2*talkWarn {
			wt := time.NewTimer(opts.talk - talkWarn)
			defer wt.Stop()
			s.warn = wt.C
		}
	}
	stopV, stopT := s.relayVideo(base), s.relayRTT(base)
	stopVideo := func() { stopV(); stopT() } // the video and the text
	defer func() { stopVideo() }()
	for {
		bctx, stop := context.WithCancel(base)
		errc := make(chan error, 1)
		go func() { errc <- s.run(bctx) }()
		ev := s.wait(ctx, errc)
		stop()
		if ev.kind != evMedia {
			<-errc
		}
		switch ev.kind {
		case evMedia:
			// The person hung up on a fax caller: the caller goes on to
			// the fax context.
			if s.fax.isFax() && s.near && ctx.Err() == nil && sideUp(s.sides[0]) {
				s.sides[0] = nil // not hung up by the deferred end
				return a.toFax(ctx)
			}
			// The far side hung up first, and the caller stays for the
			// next step of the app, for example a survey.
			if s.opts.stay && s.near && ctx.Err() == nil && sideUp(s.sides[0]) {
				s.sides[0] = nil // not hung up by the deferred end
				return errFarEnded
			}
			return mediaEnd(ctx, ev.err)
		case evEnded:
			return mediaEnd(ctx, ev.err)
		case evLimit:
			a.log.Info("dial: talk limit; the call ends", "near", s.sides[0].leg.ID(), "limit", opts.talk)
			return nil
		case evWarn:
			// One minute left: the caller hears a beep, then run starts
			// again.
			s.beepCaller(base)
		case evFax:
			// Mode "now": the person hears a beep, and the caller goes
			// on to the fax context.
			stopVideo()
			s.beepPerson(base)
			s.sides[1].end(base)
			s.sides[0], s.sides[1] = nil, nil
			return a.toFax(ctx)
		case evTransfer:
			stopVideo() // the video belongs to the two sides of the start
			if g, done := s.transfer(ctx, ev.from, ev.xfer); done {
				return g
			}
			withdraw()
			withdraw = s.offer()
		case evTake:
			stopVideo()
			s.lend(base, ev.take)
			return nil
		case evSpy:
			// run starts again with G.711, for the supervisor.
		case evRecord:
			// The first press of the record keys: run starts again
			// with the recorder.
			if s.rec = a.startRecording(ctx, s.sides[0], s.sides[0].leg.Media().Format().Rate); s.rec != nil {
				a.log.Info("dial: recording on demand", "file", s.rec.Name())
			}
		case evT38:
			if s.switchT38(base, ev.from, ev.t38) {
				return mediaEnd(ctx, s.relayFax(ctx, base))
			}
			// The other side refused: the call stays on audio. A T.38
			// request of the caller shows a fax caller.
			if ev.from == 0 && s.near && s.fax != nil {
				s.fax.found()
			}
		}
	}
}

// errFarEnded tells that the far side of a bridge hung up first and the
// incoming call is still up (options.stay).
var errFarEnded = errors.New("dial: the far side hung up")

// mediaEnd returns the result of a bridge that ended.
func mediaEnd(ctx context.Context, err error) error {
	if ctx.Err() != nil || err == nil {
		return nil // the caller hung up
	}
	if errors.Is(err, media.ErrClosed) || errors.Is(err, context.Canceled) {
		return nil // the far end hung up
	}
	return err
}

// run connects the media of the two sides until bctx ends. A voice
// bridge gets comfort noise and music on hold; a mu-law side and an
// A-law side are converted.
func (s *session) run(bctx context.Context) error {
	// Two phones with the same wideband codec get their packets with no
	// conversion. They send their own comfort noise; the bridge adds no
	// noise and no music. A recording needs G.711.
	// A supervisor needs G.711 too: accept starts run again when one
	// joins after the check.
	if s.rec == nil && s.srs == nil && s.recKeys == nil && s.gate.Load() == nil && s.opts.mode == media.ModeVoice {
		if na, nb, ok := native(s.sides[0].leg, s.sides[1].leg); ok {
			s.native.Store(true)
			if s.mon.joined.Load() == 0 {
				return media.Bridge(bctx, s.opts.mode, na, nb)
			}
		}
	}
	s.native.Store(false)
	near, far := s.sides[0].leg.Media(), s.sides[1].leg.Media()
	if s.near {
		near = s.fax.tap(near)
	}
	if s.recKeys != nil {
		seq := s.a.cfg.RecordKeys
		if s.opts.recKeys&recKeysCaller != 0 && s.near {
			near = newKeyTap(near, seq, s.recKeys)
		}
		if s.opts.recKeys&recKeysCalled != 0 {
			far = newKeyTap(far, seq, s.recKeys)
		}
	}
	if s.rec != nil {
		near, far = s.rec.Tap(near, record.Left), s.rec.Tap(far, record.Right)
	}
	if s.srs != nil {
		near, far = s.srs.Tap(near, 0), s.srs.Tap(far, 1)
	}
	if s.opts.mode == media.ModeData {
		return media.Bridge(bctx, s.opts.mode, near, far)
	}
	far = g711.Convert(far, near.Format())
	if g := s.gate.Load(); g != nil {
		// The TTY side gets the tones of the text of the other side.
		if g.side == 0 {
			near = g.tap(near)
		} else {
			far = g.tap(far)
		}
	}
	near, far = s.mon.tap(near, 0), s.mon.tap(far, 1)
	if !s.opts.cn {
		return media.Bridge(bctx, s.opts.mode, near, far)
	}
	// Each side hears noise, not dead silence, when the other side
	// sends no audio. Data mode never gets noise: it stops a modem.
	nf, ff := cn.NewFilter(near, cn.DefaultLevel), cn.NewFilter(far, cn.DefaultLevel)
	// A modem or a fax machine on a voice call: after its tone, the
	// bridge and the legs stop the noise and the music.
	var data atomic.Bool
	found := func() {
		s.a.log.Info("dial: modem or fax tone; comfort noise off", "near", s.sides[0].leg.ID(), "far", s.sides[1].leg.ID())
		for _, sd := range s.sides {
			if ns, ok := module.As[module.NoiseStopper](sd.leg); ok {
				ns.StopComfortNoise()
			}
		}
	}
	nf.WatchModem(&data, found)
	ff.WatchModem(&data, found)
	// When one side holds the call, the other side hears music.
	if s.a.music != nil && s.opts.moh {
		for _, f := range []*cn.Filter{nf, ff} {
			if m, ok := s.a.music.MusicOnHold(s.opts.class); ok {
				f.SetMusic(m)
				defer m.Close()
			}
		}
	}
	return media.Bridge(bctx, s.opts.mode, nf, ff)
}

// The kinds of event that stop the media of a session.
const (
	evMedia    = iota // the media stopped: a side hung up
	evEnded           // the incoming call ended (its context)
	evTransfer        // a side asks for a transfer
	evTake            // another session takes a side
	evT38             // a side asks to change to T.38 fax
	evSpy             // a supervisor joined a bridge with no conversion
	evFax             // the caller is a fax machine, in fax mode "now"
	evRecord          // a user pressed the record keys, and no recording runs
	evWarn            // the talk limit ends in one minute
	evLimit           // the talk limit ended
)

// event is why the media of a session stopped.
type event struct {
	kind int
	err  error
	from int // the side of a transfer
	xfer module.Transfer
	take takeReq
	t38  module.T38Switch
}

// wait waits for the next event of a session.
//
//   - ctx: the context of the incoming call. Its end ends the session
//     while sides[0] is the incoming call.
//   - errc: the result of run.
func (s *session) wait(ctx context.Context, errc <-chan error) event {
	callDone := ctx.Done()
	if !s.near {
		callDone = nil
	}
	x0, x1 := s.sides[0].xfers, s.sides[1].xfers
	if s.opts.mode == media.ModeData {
		x0, x1 = nil, nil // a data call is never transferred
	}
	// T.38 pass-through needs two sides that can change to T.38. A
	// fax that stays on audio needs nothing: data mode keeps it
	// bit-exact.
	var f0, f1 <-chan module.T38Switch
	if s.sides[0].fax != nil && s.sides[1].fax != nil && s.rec == nil && s.srs == nil {
		f0, f1 = s.sides[0].fax.T38Switches(), s.sides[1].fax.T38Switches()
	}
	faxNow := s.fax.nowChan()
	for {
		select {
		case err := <-errc:
			return event{kind: evMedia, err: err}
		case <-callDone:
			return event{kind: evEnded}
		case t := <-x0:
			return event{kind: evTransfer, from: 0, xfer: t}
		case t := <-x1:
			return event{kind: evTransfer, from: 1, xfer: t}
		case r := <-s.takes:
			return event{kind: evTake, take: r}
		case sw := <-f0:
			return event{kind: evT38, from: 0, t38: sw}
		case sw := <-f1:
			return event{kind: evT38, from: 1, t38: sw}
		case r := <-s.spies:
			if s.accept(r) {
				return event{kind: evSpy}
			}
		case <-s.recKeys:
			if s.rec == nil {
				return event{kind: evRecord}
			}
			s.rec.Pause(!s.rec.Paused())
			s.a.log.Info("dial: recording", "file", s.rec.Name(), "paused", s.rec.Paused())
		case <-s.warn:
			s.warn = nil
			return event{kind: evWarn}
		case <-s.limit:
			return event{kind: evLimit}
		case <-faxNow:
			if s.near {
				return event{kind: evFax}
			}
			faxNow = nil
		}
	}
}

// transfer does a transfer that side from asks for. It tells if the
// session is over; then g is the result of connect.
func (s *session) transfer(ctx context.Context, from int, t module.Transfer) (g error, done bool) {
	x, y := s.sides[from], s.sides[1-from]
	if t.Replaces != "" {
		// Attended: y talks to the far side of the other call of x.
		l, ok := s.a.exchange.Take(t.Replaces, x.by.User)
		if !ok {
			t.Done(false)
			return nil, false
		}
		t.Done(true)
		x.end(ctx)
		s.sides[from] = newSide(l.Leg, l.Release)
		if from == 0 {
			s.near = false
		}
		s.a.log.Info("dial: attended transfer", "by", x.by.User, "leg", y.leg.ID(), "to", l.Leg.ID())
		return nil, false
	}

	// Blind: y goes to the number, as if x dialled it for y.
	t.Done(true)
	x.end(ctx)
	s.sides[from] = nil
	caller := x.by
	caller.Context = core.ContextLocal
	s.a.log.Info("dial: blind transfer", "by", x.by.User, "leg", y.leg.ID(), "to", t.Target)
	if from == 1 && s.near {
		// y is the incoming call: the dialplan sends it on.
		s.sides[0] = nil
		return &module.Goto{Context: core.ContextLocal, Exten: t.Target, Caller: &caller}, true
	}
	s.sides[1-from] = nil
	return s.route(ctx, y, caller, t.Target), true
}

// route sends a leg that is not the incoming call to a number through
// the dialplan, and waits until the route ends.
//
//   - y: the leg.
//   - caller: the caller of the new route: the user that transferred.
//   - number: the new number.
func (s *session) route(ctx context.Context, y *side, caller guard.Caller, number string) error {
	if s.a.router == nil {
		y.end(ctx)
		return errors.New("dial: no dialplan for a blind transfer")
	}
	// The incoming call ended with the transfer: the route lives as
	// long as the leg.
	rctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	if y.ended != nil {
		go func() {
			select {
			case <-y.ended:
				cancel()
			case <-rctx.Done():
			}
		}()
	}
	defer y.end(ctx)
	err := s.a.router.Route(rctx, &legCall{side: y, caller: caller}, number)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// lend gives the side that is not r.from to another session, hangs up
// side r.from, and waits until the other session gives the leg back.
func (s *session) lend(ctx context.Context, r takeReq) {
	x := s.sides[r.from]
	if r.by != "" && x.by.User != r.by {
		close(r.resp) // only the same user can join its two calls
		return
	}
	y := s.sides[1-r.from]
	released := make(chan struct{})
	var once sync.Once
	r.resp <- module.Lent{Leg: y.leg, Release: func() { once.Do(func() { close(released) }) }}
	x.end(ctx)
	s.sides[r.from] = nil
	<-released
}

// offer offers each side under the ID of the other side, so that an
// attended transfer from the phone of one side takes the other side.
// It also lets supervisors join the call of the user of each side.
func (s *session) offer() (withdraw func()) {
	var ws []func()
	for i, sd := range s.sides {
		if sd == nil {
			continue
		}
		// A supervisor can join the call of the user of the side.
		if u := userOf(sd); u != "" && s.a.monitor != nil && s.opts.mode == media.ModeVoice {
			ws = append(ws, s.a.monitor.Watch(u, func(ctx context.Context, sp module.Spy) error {
				return s.join(ctx, i, sp)
			}))
		}
		if s.a.exchange == nil {
			continue
		}
		ws = append(ws, s.a.exchange.Offer(sd.leg.ID(), func(by string) (module.Lent, bool) {
			r := takeReq{from: i, by: by, resp: make(chan module.Lent, 1)}
			select {
			case s.takes <- r:
				l, ok := <-r.resp
				return l, ok
			case <-s.done:
				return module.Lent{}, false
			}
		}))
	}
	return func() {
		for _, w := range ws {
			w()
		}
	}
}

// legCall is a leg as an incoming call, so that the dialplan can route
// it after a blind transfer. The leg is answered already, and its
// codec cannot change.
type legCall struct {
	side   *side
	caller guard.Caller
}

func (c *legCall) ID() string                              { return c.side.leg.ID() }
func (c *legCall) Media() media.Endpoint                   { return c.side.leg.Media() }
func (c *legCall) Caller() guard.Caller                    { return c.caller }
func (c *legCall) Offered() []media.Format                 { return []media.Format{c.Media().Format()} }
func (c *legCall) Ring(context.Context) error              { return nil }
func (c *legCall) Answer(context.Context) error            { return nil }
func (c *legCall) Hangup(ctx context.Context, _ int) error { c.side.end(ctx); return nil }

// SetMode accepts the mode of the leg: a transferred call stays in
// voice mode.
func (c *legCall) SetMode(m media.Mode) error {
	if m != media.ModeVoice {
		return errors.New("dial: a transferred leg cannot change to data mode")
	}
	return nil
}

// SetFormat keeps the codec of the leg: the bridge converts a mu-law
// side and an A-law side.
func (c *legCall) SetFormat(media.Format) error { return nil }

// switchT38 asks the other side to change to T.38 when side from asks
// for it, and answers side from. It tells if the two sides changed.
//
//   - ctx: the context of the media.
//   - from: the side that asks.
//   - sw: its request.
func (s *session) switchT38(ctx context.Context, from int, sw module.T38Switch) bool {
	other := s.sides[1-from].fax
	p, err := other.SwitchT38(ctx, sw.Params)
	if err != nil {
		s.a.log.Info("dial: no T.38", "err", err)
		sw.Reply(module.T38Params{}, false)
		return false
	}
	sw.Reply(p, true)
	return true
}

// relayFax relays the T.38 packets of the two sides until one side
// hangs up, or the incoming call ends while it is a side.
//
//   - ctx: the context of the incoming call.
//   - base: the context of the media.
func (s *session) relayFax(ctx, base context.Context) error {
	if s.near {
		base = ctx
	}
	return media.RelayPackets(base, s.sides[0].fax.FaxMedia(), s.sides[1].fax.FaxMedia())
}

// acceptVideo makes the incoming call answer with the video codecs of
// the far leg, when both have video.
func acceptVideo(call module.Call, far module.Leg) {
	vc, ok := module.As[module.VideoCall](call)
	if !ok {
		return
	}
	if fv, ok := module.As[module.Video](far); ok {
		if codecs := fv.VideoCodecs(); len(codecs) > 0 {
			vc.AcceptVideo(codecs) // an error answers with no video
		}
	}
}

// relayVideo relays the video packets of the two sides, when both have
// video, until the returned function is called or a side ends.
//
//   - ctx: the context of the media.
func (s *session) relayVideo(ctx context.Context) (stop func()) {
	a, okA := module.As[module.Video](s.sides[0].leg)
	b, okB := module.As[module.Video](s.sides[1].leg)
	if !okA || !okB {
		return func() {}
	}
	ma, mb := a.VideoMedia(), b.VideoMedia()
	if ma == nil || mb == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Each side gets the payload types of its own answer.
		toA := &ptRewriter{PacketEndpoint: ma, pts: ptMap(b.VideoCodecs(), a.VideoCodecs())}
		toB := &ptRewriter{PacketEndpoint: mb, pts: ptMap(a.VideoCodecs(), b.VideoCodecs())}
		media.RelayPackets(ctx, toA, toB)
	}()
	var once sync.Once
	return func() { once.Do(func() { cancel(); <-done }) }
}

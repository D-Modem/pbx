package sccp

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/sccp"
)

// The states of a phone.
const (
	stIdle    = iota // on hook, no call
	stDialing        // off hook: dial tone and digits
	stCall           // a call that the phone makes or that it answered
	stRinging        // a call rings the phone
	stDead           // off hook after a call ended: the phone waits for on hook
)

// The messages of the phone goroutine.
type (
	// phoneMsg is a message from the phone.
	phoneMsg struct{ m sccp.Message }
	// ringReq is a call to the phone from Dial.
	ringReq struct {
		ctx    context.Context
		inst   uint32
		opts   module.DialOptions
		result chan ringResult
	}
	// ringResult is the end of a ringReq: the answered call, or why not.
	ringResult struct {
		call *pcall
		err  error
	}
	// cancelMsg tells that the caller of a ringReq stopped.
	cancelMsg struct{ r *ringReq }
	// endMsg tells that a call ended.
	endMsg struct {
		c     *pcall
		cause int
	}
	// digitTimer tells that the digit time ended.
	digitTimer struct{ gen int }
	// mwiMsg tells that the voicemail of a user changed.
	mwiMsg struct{}
)

// phone is one registered phone: its TCP session. One goroutine (run)
// owns the state: the messages of the phone, the dial requests and the
// timers come to it as messages.
type phone struct {
	c       *Channel
	dev     *DeviceConfig
	conn    net.Conn
	log     *slog.Logger
	version uint8 // the protocol version of the phone
	local   netip.Addr
	msgs    chan any
	quit    chan struct{} // closed when run ends

	wmu sync.Mutex // serializes the writes
	w   *bufio.Writer
	buf []byte

	busy atomic.Bool // the phone has a call or dials

	// The state of run.
	ctx      context.Context
	state    int
	codec    codec
	call     *pcall   // the current call; nil if none
	ringing  *ringReq // the call that rings the phone
	line     uint32   // the line of the current call or of the dialling
	ref      uint32   // the call reference of the dialling
	dialled  string
	redial   string
	timer    *time.Timer
	timerGen int
}

// serve runs the session of one TCP connection: the registration, then
// the messages of the phone until the connection ends.
func (c *Channel) serve(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	ra, _ := netip.ParseAddrPort(conn.RemoteAddr().String())
	if !c.allowed(ra.Addr()) {
		c.log.Warn("sccp: connection from an address that is not allowed", "addr", ra)
		return
	}
	r := bufio.NewReader(conn)
	buf := make([]byte, sccp.HeaderSize+sccp.MaxData)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	m, err := sccp.Read(r, buf)
	if err != nil || m.ID != sccp.Register {
		return
	}
	reg, err := sccp.ParseRegister(m.Data)
	if err != nil {
		return
	}
	la, _ := netip.ParseAddrPort(conn.LocalAddr().String())
	p := &phone{c: c, conn: conn, version: reg.Version, local: la.Addr().Unmap(), msgs: make(chan any, 64),
		quit: make(chan struct{}), w: bufio.NewWriter(conn), codec: c.prefer[0]}
	p.dev = c.devices[reg.Name]
	if p.dev == nil {
		c.log.Warn("sccp: unknown device", "name", reg.Name, "addr", ra)
		p.send(sccp.NewRegisterReject("Unknown device"))
		return
	}
	p.log = c.log.With("device", reg.Name)
	p.log.Info("sccp: registered", "addr", ra, "type", reg.Type, "version", reg.Version)
	p.send(sccp.NewRegisterAck(c.keepAlive), sccp.NewEmpty(sccp.CapabilitiesReq))
	c.attach(p)
	defer c.detach(p)

	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go p.run(pctx)
	defer func() { <-p.quit }()
	for {
		conn.SetReadDeadline(time.Now().Add(3 * c.keepAlive))
		m, err := sccp.Read(r, buf)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				p.log.Info("sccp: session ended", "err", err)
			}
			return
		}
		switch m.ID {
		case sccp.KeepAlive:
			p.send(sccp.NewEmpty(sccp.KeepAliveAck))
		case sccp.Unregister:
			p.send(sccp.Message{ID: 0x0118, Data: make([]byte, 4)}) // UnregisterAck, status OK
			p.log.Info("sccp: unregistered")
			return
		default:
			// The data refers to buf: give run a copy.
			if !p.post(phoneMsg{sccp.Message{ID: m.ID, Data: slices.Clone(m.Data)}}) {
				return
			}
		}
	}
}

// post gives a message to the phone goroutine. It returns false if the
// session ended.
func (p *phone) post(m any) bool {
	select {
	case p.msgs <- m:
		return true
	case <-p.quit:
		return false
	}
}

// send writes messages to the phone.
func (p *phone) send(ms ...sccp.Message) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	for _, m := range ms {
		p.buf = m.Append(p.buf[:0])
		p.w.Write(p.buf)
	}
	p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := p.w.Flush(); err != nil {
		p.conn.Close()
	}
}

// run handles the messages of the phone until ctx ends.
func (p *phone) run(ctx context.Context) {
	p.ctx = ctx
	defer close(p.quit)
	defer p.shutdown()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-p.msgs:
			p.handle(m)
		}
	}
}

// shutdown ends the calls of a phone whose session ended.
func (p *phone) shutdown() {
	p.stopTimer()
	if p.ringing != nil {
		p.ringing.result <- ringResult{err: &module.DialError{Cause: 20, Text: "sccp: the phone is lost"}}
		p.ringing = nil
	}
	if p.call != nil {
		p.call.close(41)
		p.call = nil
	}
	p.busy.Store(false)
	// Answer the requests that wait in the queue.
	for {
		select {
		case m := <-p.msgs:
			if r, ok := m.(*ringReq); ok {
				r.result <- ringResult{err: &module.DialError{Cause: 20, Text: "sccp: the phone is lost"}}
			}
		default:
			return
		}
	}
}

// handle runs one message of the phone goroutine.
func (p *phone) handle(m any) {
	switch m := m.(type) {
	case phoneMsg:
		p.onPhone(m.m)
	case *ringReq:
		p.onRing(m)
	case cancelMsg:
		p.onCancel(m.r)
	case endMsg:
		p.onEnd(m.c, m.cause)
	case digitTimer:
		if m.gen == p.timerGen && p.state == stDialing {
			if p.dialled == "" {
				p.toDead(sccp.ToneReorder)
			} else {
				p.route()
			}
		}
	case mwiMsg:
		p.setMWI()
	}
}

// onPhone handles one message from the phone.
func (p *phone) onPhone(m sccp.Message) {
	switch m.ID {
	case sccp.CapabilitiesRes:
		p.chooseCodec(sccp.ParseCapabilities(m.Data))
	case sccp.ButtonTemplateReq:
		var bs []sccp.Button
		for i := range p.dev.Lines {
			bs = append(bs, sccp.Button{Instance: uint8(i + 1), Kind: sccp.StimLine})
		}
		for i := range p.dev.SpeedDials {
			bs = append(bs, sccp.Button{Instance: uint8(i + 1), Kind: sccp.StimSpeedDial})
		}
		p.send(sccp.NewButtonTemplate(bs))
	case sccp.LineStatReq:
		n := sccp.ParseUint(m.Data)
		if n >= 1 && int(n) <= len(p.dev.Lines) {
			l := p.dev.Lines[n-1]
			p.send(sccp.NewLineStat(n, l.User, labelOf(l)))
		}
	case sccp.SpeedDialStatReq:
		n := sccp.ParseUint(m.Data)
		if n >= 1 && int(n) <= len(p.dev.SpeedDials) {
			s := p.dev.SpeedDials[n-1]
			p.send(sccp.NewSpeedDialStat(n, s.Number, cmpOr(s.Label, s.Number)))
		}
	case sccp.ForwardStatReq:
		p.send(sccp.NewForwardStat(sccp.ParseUint(m.Data)))
	case sccp.TimeDateReq:
		p.send(sccp.NewDefineTimeDate(time.Now()))
	case sccp.SoftKeyTemplateReq:
		p.send(sccp.NewSoftKeyTemplate())
	case sccp.SoftKeySetReq:
		p.send(sccp.NewSoftKeySets(), sccp.NewSelectSoftKeys(sccp.Line{}, sccp.SetOnHook))
	case sccp.VersionReq:
		p.send(sccp.NewVersionRes("D-PBX"))
	case sccp.ServerReq:
		la, _ := netip.ParseAddrPort(p.conn.LocalAddr().String())
		p.send(sccp.NewServerRes("D-PBX", la))
	case sccp.RegisterAvailableLines:
		p.setMWI()
	case sccp.OffHook:
		p.offHook(sccp.ParseHook(m.Data).Instance)
	case sccp.OnHook:
		p.onHook()
	case sccp.KeypadButton:
		if d := sccp.Digit(sccp.ParseKey(m.Data).Code); d != 0 {
			p.onDigit(d)
		}
	case sccp.SoftKeyEvent:
		p.onSoftKey(sccp.ParseKey(m.Data))
	case sccp.Stimulus:
		p.onStimulus(sccp.ParseKey(m.Data))
	case sccp.EnblocCall:
		if p.state == stIdle {
			p.offHook(0)
			p.dialled = sccp.ParseEnbloc(m.Data)
			p.route()
		}
	case sccp.OpenReceiveChannelAck:
		a := sccp.ParseOpenAck(m.Data, p.version)
		if p.call != nil && p.call.ref == a.Ref {
			p.call.opened(a)
		}
	}
}

// labelOf returns the label of a line.
func labelOf(l LineConfig) string { return cmpOr(l.Label, l.User) }

// cmpOr returns the first value that is not empty.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// chooseCodec takes the first codec of the configuration that the
// phone has. A phone that tells no known codec keeps the first codec.
func (p *phone) chooseCodec(caps []uint32) {
	for _, cd := range p.c.prefer {
		if slices.Contains(caps, cd.id) {
			p.codec = cd
			return
		}
	}
}

// setMWI sets the message lamp of the phone from the voicemail of its
// first line.
func (p *phone) setMWI() {
	mode := sccp.LampOff
	if p.c.waiting(p.dev.Lines[0].User) {
		mode = sccp.LampOn
	}
	p.send(sccp.NewSetLamp(sccp.StimVoicemail, 0, mode))
}

// lineOr returns a line instance, or line 1 for 0 or an unknown line.
func (p *phone) lineOr(inst uint32) uint32 {
	if inst < 1 || int(inst) > len(p.dev.Lines) {
		return 1
	}
	return inst
}

// offHook handles the handset, the speaker key, the New Call soft key
// or a line key: it answers a call that rings, or gives the dial tone.
//
//   - inst: the line; 0 for the first line.
func (p *phone) offHook(inst uint32) {
	switch p.state {
	case stRinging:
		p.answer()
	case stIdle:
		p.state = stDialing
		p.busy.Store(true)
		p.line, p.ref, p.dialled = p.lineOr(inst), p.c.nextRef(), ""
		l := sccp.Line{Instance: p.line, Ref: p.ref}
		p.send(sccp.NewSetLamp(sccp.StimLine, p.line, sccp.LampOn),
			sccp.NewCallState(sccp.StateOffHook, l),
			sccp.NewActivateCallPlane(p.line),
			sccp.NewStartTone(sccp.ToneDial, l),
			sccp.NewSelectSoftKeys(l, sccp.SetOffHook))
		p.startTimer(p.c.firstDigit)
	}
}

// onHook ends the call or the dialling of the phone.
func (p *phone) onHook() {
	switch p.state {
	case stCall:
		p.call.close(16)
		p.call = nil
	case stRinging:
		return // the handset is still down
	}
	p.toIdle()
}

// onDigit handles a key of the keypad: a digit of the number, or a
// DTMF key in a call.
func (p *phone) onDigit(d byte) {
	switch p.state {
	case stDialing:
		l := sccp.Line{Instance: p.line, Ref: p.ref}
		if d == '#' && p.dialled != "" {
			p.route()
			return
		}
		if p.dialled == "" {
			p.send(sccp.NewStopTone(l), sccp.NewSelectSoftKeys(l, sccp.SetDigits))
		}
		p.dialled += string(d)
		// Start at once when no longer number can match the digit map.
		if _, more := p.c.digits.Check(p.dialled); !more {
			p.route()
			return
		}
		p.startTimer(p.c.nextDigit)
	case stCall:
		p.call.key(d)
	}
}

// onSoftKey handles a soft key.
func (p *phone) onSoftKey(k sccp.Key) {
	switch k.Code {
	case sccp.KeyNewCall:
		p.offHook(k.Instance)
	case sccp.KeyAnswer:
		if p.state == stRinging {
			p.answer()
		}
	case sccp.KeyEndCall:
		if p.state == stRinging {
			p.decline()
			return
		}
		p.onHook()
	case sccp.KeyDial:
		if p.state == stDialing && p.dialled != "" {
			p.route()
		}
	case sccp.KeyBkspc:
		if p.state == stDialing && p.dialled != "" {
			p.dialled = p.dialled[:len(p.dialled)-1]
			p.startTimer(p.c.nextDigit)
		}
	case sccp.KeyRedial:
		p.redialLast(k.Instance)
	}
}

// onStimulus handles a feature button: a line, a speed dial or redial.
func (p *phone) onStimulus(k sccp.Key) {
	switch k.Code {
	case sccp.StimLine:
		if p.state == stIdle || p.state == stRinging {
			p.offHook(k.Instance)
		}
	case sccp.StimRedial:
		p.redialLast(0)
	case sccp.StimSpeedDial:
		if k.Instance < 1 || int(k.Instance) > len(p.dev.SpeedDials) {
			return
		}
		p.dialNumber(0, p.dev.SpeedDials[k.Instance-1].Number)
	}
}

// redialLast calls the last number again.
func (p *phone) redialLast(inst uint32) {
	if p.redial != "" {
		p.dialNumber(inst, p.redial)
	}
}

// dialNumber calls a number from on hook or from the dial tone, for
// redial and the speed dials.
func (p *phone) dialNumber(inst uint32, number string) {
	if p.state == stIdle {
		p.offHook(inst)
	}
	if p.state == stDialing && p.dialled == "" {
		p.send(sccp.NewStopTone(sccp.Line{Instance: p.line, Ref: p.ref}))
		p.dialled = number
		p.route()
	}
}

// route starts the call of the dialled number in the dialplan.
func (p *phone) route() {
	p.stopTimer()
	ctx, r := p.c.routerCtx()
	if r == nil {
		p.toDead(sccp.ToneReorder)
		return
	}
	dest := p.dialled
	p.redial = dest
	c, err := p.newCall(p.line, p.ref, sccp.Outbound)
	if err != nil {
		p.log.Warn("sccp: no RTP port", "err", err)
		p.toDead(sccp.ToneReorder)
		return
	}
	p.call, p.state = c, stCall
	l := c.ln()
	user := p.dev.Lines[p.line-1]
	p.send(sccp.NewCallState(sccp.StateProceed, l),
		sccp.NewDialedNumber(dest, l),
		sccp.NewCallInfo(sccp.Party{Name: labelOf(user), Number: user.User}, sccp.Party{Number: dest}, l, sccp.Outbound),
		sccp.NewSelectSoftKeys(l, sccp.SetRingOut))
	call := &inCall{pcall: c, caller: p.caller(user)}
	p.log.Info("sccp: call", "id", c.ID(), "dest", dest)
	go func() {
		err := r.Route(ctx, call, dest)
		cause := 16
		var de *module.DialError
		switch {
		case errors.As(err, &de):
			cause = de.Cause
		case err != nil && !errors.Is(err, context.Canceled):
			p.log.Info("sccp: call ended", "id", c.ID(), "dest", dest, "err", err)
			cause = 41
		}
		call.Hangup(context.Background(), cause)
	}()
}

// onRing handles a call to the phone: it rings an idle phone.
func (p *phone) onRing(r *ringReq) {
	if r.ctx.Err() != nil {
		r.result <- ringResult{err: dialError(r.ctx)}
		return
	}
	if p.state != stIdle {
		r.result <- ringResult{err: &module.DialError{Cause: 17, Text: "sccp: the phone is busy"}}
		return
	}
	c, err := p.newCall(r.inst, p.c.nextRef(), sccp.Inbound)
	if err != nil {
		r.result <- ringResult{err: &module.DialError{Cause: 34, Text: "sccp: no RTP port: " + err.Error()}}
		return
	}
	p.state, p.ringing, p.call, p.line = stRinging, r, c, r.inst
	p.busy.Store(true)
	l := c.ln()
	user := p.dev.Lines[r.inst-1]
	from := sccp.Party{Name: r.opts.Caller.Name, Number: r.opts.From}
	if r.opts.Hide {
		from = sccp.Party{Name: "Private"}
	}
	p.send(sccp.NewCallState(sccp.StateRingIn, l),
		sccp.NewCallInfo(from, sccp.Party{Name: labelOf(user), Number: user.User}, l, sccp.Inbound),
		sccp.NewSelectSoftKeys(l, sccp.SetRingIn),
		sccp.NewSetLamp(sccp.StimLine, r.inst, sccp.LampBlink),
		sccp.NewSetRinger(sccp.RingInside),
		sccp.NewActivateCallPlane(r.inst))
	go func() {
		select {
		case <-r.ctx.Done():
			p.post(cancelMsg{r})
		case <-p.quit:
		case <-c.done:
		}
	}()
}

// answer connects the call that rings the phone.
func (p *phone) answer() {
	r, c := p.ringing, p.call
	p.ringing, p.state = nil, stCall
	l := c.ln()
	p.send(sccp.NewSetRinger(sccp.RingOff),
		sccp.NewSetLamp(sccp.StimLine, c.line, sccp.LampOn),
		sccp.NewCallState(sccp.StateOffHook, l))
	p.connect(c)
	r.result <- ringResult{call: c}
}

// decline refuses the call that rings the phone (the End Call soft
// key): the caller gets busy.
func (p *phone) decline() {
	r, c := p.ringing, p.call
	p.ringing, p.call = nil, nil
	c.close(17)
	p.toIdle()
	r.result <- ringResult{err: &module.DialError{Cause: 17, Text: "sccp: declined", Declined: true}}
}

// onCancel stops the ring of a call whose caller stopped.
func (p *phone) onCancel(r *ringReq) {
	if p.ringing != r {
		return
	}
	c := p.call
	p.ringing, p.call = nil, nil
	c.close(16)
	p.toIdle()
	r.result <- ringResult{err: dialError(r.ctx)}
}

// connect shows a call as connected and starts its audio.
func (p *phone) connect(c *pcall) {
	l := c.ln()
	p.send(sccp.NewStopTone(l),
		sccp.NewActivateCallPlane(c.line),
		sccp.NewSelectSoftKeys(l, sccp.SetConnected),
		sccp.NewCallState(sccp.StateConnected, l))
	c.openMedia()
}

// onEnd handles the end of a call from the far side.
func (p *phone) onEnd(c *pcall, cause int) {
	if p.call != c {
		return
	}
	p.call = nil
	if p.ringing != nil {
		p.ringing = nil
		p.toIdle()
		return
	}
	tone := 0
	switch cause {
	case 16, 31:
	case 17:
		tone = sccp.ToneBusy
	default:
		tone = sccp.ToneReorder
	}
	p.toDead(tone)
}

// toDead keeps the phone off hook with no call, with a tone, until the
// user hangs up.
//
//   - tone: the tone to play; 0 for none.
func (p *phone) toDead(tone int) {
	p.stopTimer()
	p.state = stDead
	l := sccp.Line{Instance: p.line, Ref: p.ref}
	p.send(sccp.NewSelectSoftKeys(l, sccp.SetConnected))
	if tone != 0 {
		p.send(sccp.NewStartTone(tone, l))
	}
}

// toIdle returns the phone to on hook with no call.
func (p *phone) toIdle() {
	p.stopTimer()
	l := sccp.Line{Instance: p.line, Ref: p.ref}
	p.state, p.dialled = stIdle, ""
	p.busy.Store(false)
	p.send(sccp.NewSetRinger(sccp.RingOff),
		sccp.NewStopTone(l),
		sccp.NewCallState(sccp.StateOnHook, l),
		sccp.NewClearPrompt(l),
		sccp.NewSetLamp(sccp.StimLine, p.line, sccp.LampOff),
		sccp.NewSelectSoftKeys(sccp.Line{}, sccp.SetOnHook),
		sccp.NewDefineTimeDate(time.Now()))
}

// startTimer starts the digit timer.
func (p *phone) startTimer(d time.Duration) {
	p.stopTimer()
	gen := p.timerGen
	p.timer = time.AfterFunc(d, func() { p.post(digitTimer{gen}) })
}

// stopTimer stops the digit timer. A late message of the old timer has
// an old generation and does nothing.
func (p *phone) stopTimer() {
	p.timerGen++
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

// dial rings a line of the phone and returns when the phone answers.
func (p *phone) dial(ctx context.Context, inst uint32, opts module.DialOptions) (module.Leg, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ringTimeout)
		defer cancel()
	}
	r := &ringReq{ctx: ctx, inst: inst, opts: opts, result: make(chan ringResult, 1)}
	if !p.post(r) {
		return nil, &module.DialError{Cause: 20, Text: "sccp: the phone is lost"}
	}
	select {
	case res := <-r.result:
		if res.err != nil {
			return nil, res.err
		}
		return &leg{pcall: res.call}, nil
	case <-p.quit:
		return nil, &module.DialError{Cause: 20, Text: "sccp: the phone is lost"}
	}
}

// dialError makes the error of a call that the phone did not answer.
func dialError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &module.DialError{Cause: 19, Text: "sccp: no answer"}
	}
	return &module.DialError{Cause: 16, Text: "sccp: canceled"}
}

// ringTimeout is the longest time that a dial rings a phone when its
// context has no deadline.
const ringTimeout = 3 * time.Minute

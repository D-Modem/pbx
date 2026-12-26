package q931

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// The timers of the call control (Q.931 table 9-1), as variables for
// the tests.
var (
	T303 = 4 * time.Second  // wait for an answer to SETUP
	T305 = 30 * time.Second // wait for RELEASE after DISCONNECT
	T308 = 4 * time.Second  // wait for RELEASE COMPLETE after RELEASE
)

// DataLink carries the messages of the call control: a Q.921 link.
type DataLink interface {
	Send(msg []byte) error
	Messages() <-chan []byte
}

// State is a call state (Q.931 2.1 and 2.2).
type State uint8

// The call states that D-PBX uses. The values are the values of the
// call state element.
const (
	StateNull          State = 0
	StateInitiated     State = 1  // SETUP sent
	StateOutProceeding State = 3  // CALL PROCEEDING received
	StateDelivered     State = 4  // ALERTING received
	StatePresent       State = 6  // SETUP received
	StateReceived      State = 7  // ALERTING sent
	StateConnectReq    State = 8  // CONNECT sent
	StateInProceeding  State = 9  // CALL PROCEEDING sent
	StateActive        State = 10 // answered
	StateDisconnectReq State = 11 // DISCONNECT sent
	StateDisconnectInd State = 12 // DISCONNECT received
	StateReleaseReq    State = 19 // RELEASE sent
)

// The errors of Originate.
var (
	ErrNoChannel = errors.New("q931: no free B channel")
	ErrGlare     = errors.New("q931: the network took the channel of the call")
)

// Config is the configuration of a span: one D channel and its B
// channels.
type Config struct {
	Network  bool  // the network side; false for the user side
	PRI      bool  // a primary rate interface; false for basic rate
	Channels []int // the B channels, for example 1 to 15 and 17 to 31 on E1
	ULaw     bool  // G.711 µ-law; false for A-law
	Log      *slog.Logger
}

// Setup is the content of a SETUP.
type Setup struct {
	Called  Number
	Calling *Number // nil for none
	Bearer  Bearer
	// LowLayer is the low layer compatibility element; nil for none.
	// ISDN terminal adapters often give their rate adaption here and
	// not in the bearer capability.
	LowLayer *Bearer
	Channel  int // the B channel; 0 for any
	// Facility is the content of the facility element, or nil (Q.932),
	// for example the invoke of a call completion recall.
	Facility []byte
}

// DataProtocol returns the protocol of a data call on the B channel
// (Bearer.DataProtocol). The low layer compatibility wins over the
// bearer capability. It returns "" for a call that is not a data call.
func (st Setup) DataProtocol() string {
	if st.Bearer.Transfer != TransferDigital {
		return ""
	}
	if st.LowLayer != nil {
		if p := st.LowLayer.DataProtocol(); p != "" {
			return p
		}
	}
	return st.Bearer.DataProtocol()
}

// key finds a call by its call reference and by the side that made it.
type key struct {
	cr    uint16
	local bool // D-PBX made the call reference
}

// Span runs the call control of one D channel.
type Span struct {
	cfg      Config
	dl       DataLink
	incoming func(*Call)

	mu     sync.Mutex
	calls  map[key]*Call
	busy   map[int]*Call // the B channels in use
	nextCR uint16
}

// NewSpan makes the call control of a span.
//
//   - dl: the data link of the D channel.
//   - incoming: takes each new incoming call, in a new goroutine.
func NewSpan(cfg Config, dl DataLink, incoming func(*Call)) *Span {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Span{cfg: cfg, dl: dl, incoming: incoming, calls: make(map[key]*Call), busy: make(map[int]*Call)}
}

// crLen returns the length of the call reference.
func (s *Span) crLen() int {
	if s.cfg.PRI {
		return 2
	}
	return 1
}

// Run processes the messages of the data link until ctx ends.
func (s *Span) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			for _, c := range s.calls {
				s.finish(c, Event{Kind: Released, Cause: 41})
			}
			s.mu.Unlock()
			return
		case b := <-s.dl.Messages():
			m, err := Decode(b)
			if err != nil {
				s.cfg.Log.Debug("q931: message dropped", "err", err)
				continue
			}
			s.handle(m)
		}
	}
}

// send encodes and sends a message of a call. The lock is held.
func (s *Span) send(c *Call, t Type, ies ...IE) error {
	m := Message{CRLen: s.crLen(), CR: c.cr, FromDst: !c.local, Type: t, IEs: ies}
	return s.dl.Send(m.Append(nil))
}

// reply sends a message on a call reference with no call.
func (s *Span) reply(m Message, t Type, ies ...IE) {
	r := Message{CRLen: m.CRLen, CR: m.CR, FromDst: !m.FromDst, Type: t, IEs: ies}
	s.dl.Send(r.Append(nil))
}

// cause makes a cause element.
func cause(v uint8) IE {
	loc := uint8(0) // user
	return IE{ID: IECause, Data: Cause{Value: v, Location: loc}.Append(nil)}
}

// channelIE makes the channel identification of a call: exclusive.
func (s *Span) channelIE(ch int) IE {
	return IE{ID: IEChannel, Data: Channel{Exclusive: true, Number: ch}.Append(nil, s.cfg.PRI)}
}

// free returns a free B channel, or 0. The lock is held.
func (s *Span) free() int {
	// The network side takes channels from the top, the user side
	// from the bottom, to make collisions rare.
	n := len(s.cfg.Channels)
	for i := range n {
		ch := s.cfg.Channels[i]
		if s.cfg.Network {
			ch = s.cfg.Channels[n-1-i]
		}
		if s.busy[ch] == nil {
			return ch
		}
	}
	return 0
}

// valid tells if ch is a B channel of the span.
func (s *Span) valid(ch int) bool {
	for _, c := range s.cfg.Channels {
		if c == ch {
			return true
		}
	}
	return false
}

// Originate takes a B channel and sends SETUP. Read the events of the
// call to know when it rings, answers or ends.
func (s *Span) Originate(st Setup) (*Call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := st.Channel
	if ch == 0 {
		ch = s.free()
	}
	if ch == 0 || !s.valid(ch) || s.busy[ch] != nil {
		return nil, ErrNoChannel
	}
	cr := s.newCR()
	c := s.newCall(key{cr, true}, st, ch)
	c.state = StateInitiated
	ies := []IE{{IEBearer, st.Bearer.Append(nil)}, s.channelIE(ch)}
	if st.Calling != nil {
		ies = append(ies, IE{IECalling, st.Calling.AppendCalling(nil)})
	}
	ies = append(ies, IE{IECalled, st.Called.AppendCalled(nil)}, IE{ID: IESendComplete})
	if st.Facility != nil {
		ies = append(ies, IE{IEFacility, st.Facility})
	}
	c.setup = ies
	if err := s.send(c, MsgSetup, ies...); err != nil {
		s.drop(c)
		return nil, err
	}
	s.timer(c, T303, func() {
		if c.state != StateInitiated {
			return
		}
		if !c.retried {
			c.retried = true
			s.send(c, MsgSetup, c.setup...)
			s.timer(c, T303, func() {
				if c.state == StateInitiated {
					s.finish(c, Event{Kind: Released, Cause: 102})
					s.drop(c)
				}
			})
		}
	})
	return c, nil
}

// Register sends REGISTER with a facility element: a call reference
// with no B channel for a supplementary service, for example a call
// completion request (Q.932 6.3). Read the events of the call for the
// answer. Release ends it.
//
//   - fac: the content of the facility element.
func (s *Span) Register(fac []byte) (*Call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.newCall(key{s.newCR(), true}, Setup{Facility: fac}, 0)
	c.Register = true
	return c, s.start(c, MsgRegister, IE{IEFacility, fac})
}

// Signal sends a SETUP with no B channel: a call independent signalling
// connection (ECMA-165 7.3). The far end answers with CONNECT or ends
// the call; both events can have a facility element. Release ends it.
//
//   - st: the numbers and the facility element. The bearer and the
//     channel are ignored.
func (s *Span) Signal(st Setup) (*Call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Channel = 0
	c := s.newCall(key{s.newCR(), true}, st, 0)
	c.Signal = true
	// The bearer of ECMA-165: unrestricted digital information, coded
	// to the ISO/IEC standard, packet mode.
	ies := []IE{{IEBearer, []byte{0xa8, 0x80}}, {IEChannel, Channel{Exclusive: true, DChannel: true}.Append(nil, s.cfg.PRI)}}
	if st.Calling != nil {
		ies = append(ies, IE{IECalling, st.Calling.AppendCalling(nil)})
	}
	ies = append(ies, IE{IECalled, st.Called.AppendCalled(nil)})
	if st.Facility != nil {
		ies = append(ies, IE{IEFacility, st.Facility})
	}
	return c, s.start(c, MsgSetup, ies...)
}

// start sends the first message of a call with no B channel, and ends
// the call if no answer comes in T303. The lock is held.
func (s *Span) start(c *Call, t Type, ies ...IE) error {
	c.state = StateInitiated
	if err := s.send(c, t, ies...); err != nil {
		s.drop(c)
		return err
	}
	s.timer(c, T303, func() {
		if c.state == StateInitiated {
			s.finish(c, Event{Kind: Released, Cause: 102})
			s.drop(c)
		}
	})
	return nil
}

// newCR returns a call reference that is not in use. The lock is held.
func (s *Span) newCR() uint16 {
	max := uint16(0x7fff)
	if !s.cfg.PRI {
		max = 0x7f
	}
	for {
		s.nextCR = s.nextCR%max + 1
		if s.calls[key{s.nextCR, true}] == nil {
			return s.nextCR
		}
	}
}

// newCall records a call. The lock is held.
func (s *Span) newCall(k key, st Setup, ch int) *Call {
	c := &Call{s: s, cr: k.cr, local: k.local, Setup: st, Channel: ch, Outgoing: k.local,
		ev: make(chan Event, 8), done: make(chan struct{})}
	s.calls[k] = c
	if ch != 0 {
		s.busy[ch] = c
	}
	return c
}

// drop forgets a call and frees its B channel. The lock is held.
func (s *Span) drop(c *Call) {
	c.state = StateNull
	c.gen++
	delete(s.calls, key{c.cr, c.local})
	if c.Channel != 0 && s.busy[c.Channel] == c {
		delete(s.busy, c.Channel)
	}
}

// finish ends a call for its user. The lock is held.
func (s *Span) finish(c *Call, ev Event) {
	if c.ended {
		return
	}
	c.ended = true
	c.post(ev)
	close(c.done)
}

// timer runs f after d with the lock held, if the call has not changed
// its timer since. The lock is held.
func (s *Span) timer(c *Call, d time.Duration, f func()) {
	c.gen++
	gen := c.gen
	time.AfterFunc(d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if c.gen == gen {
			f()
		}
	})
}

// release sends RELEASE and waits for RELEASE COMPLETE. The lock is
// held.
func (s *Span) release(c *Call, v uint8) {
	c.state = StateReleaseReq
	s.send(c, MsgRelease, cause(v))
	s.timer(c, T308, func() {
		s.send(c, MsgRelease, cause(v))
		s.timer(c, T308, func() { s.drop(c) })
	})
}

// handle processes one message from the far end.
func (s *Span) handle(m Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.CR == 0 && m.CRLen > 0 || m.CRLen == 0 {
		s.global(m)
		return
	}
	c := s.calls[key{m.CR, m.FromDst}]
	if c == nil {
		switch m.Type {
		case MsgSetup:
			if !m.FromDst {
				s.onSetup(m)
			}
		case MsgRegister:
			if !m.FromDst {
				c := s.newCall(key{m.CR, false}, Setup{Facility: m.Get(IEFacility)}, 0)
				c.Register, c.state = true, StateInProceeding
				go s.incoming(c)
			}
		case MsgReleaseComplete:
		case MsgRelease:
			s.reply(m, MsgReleaseComplete)
		case MsgStatus:
		default:
			s.reply(m, MsgReleaseComplete, cause(81)) // invalid call reference value
		}
		return
	}
	fac := m.Get(IEFacility)
	switch m.Type {
	case MsgFacility:
		if c.Register {
			c.gen++ // the answer to REGISTER: stop T303
			c.state = StateActive
		}
		c.post(Event{Kind: Facility, Facility: fac})
	case MsgCallProceeding, MsgSetupAck, MsgAlerting, MsgProgress, MsgConnect:
		if !c.local || c.ended {
			return
		}
		if ie := m.Get(IEChannel); ie != nil {
			if ch, err := ParseChannel(ie); err == nil && ch.Number != 0 && ch.Number != c.Channel {
				if !s.valid(ch.Number) || s.busy[ch.Number] != nil {
					s.finish(c, Event{Kind: Released, Cause: 44})
					c.state = StateDisconnectReq
					s.send(c, MsgDisconnect, cause(44))
					s.timer(c, T305, func() { s.release(c, 44) })
					return
				}
				if s.busy[c.Channel] == c {
					delete(s.busy, c.Channel)
				}
				c.Channel = ch.Number
				s.busy[c.Channel] = c
			}
		}
		switch m.Type {
		case MsgCallProceeding, MsgSetupAck:
			c.state = StateOutProceeding
			c.gen++ // stop T303
		case MsgAlerting:
			c.state = StateDelivered
			c.gen++
			c.post(Event{Kind: Ringing, Facility: fac})
		case MsgProgress:
			c.gen++
			c.post(Event{Kind: Progress})
		case MsgConnect:
			c.state = StateActive
			c.gen++
			s.send(c, MsgConnectAck)
			c.post(Event{Kind: Answered, Facility: fac})
		}
	case MsgConnectAck:
		if c.state == StateConnectReq {
			c.state = StateActive
		}
	case MsgDisconnect:
		v := uint8(16)
		if ie := m.Get(IECause); ie != nil {
			if cc, err := ParseCause(ie); err == nil {
				v = cc.Value
			}
		}
		s.finish(c, Event{Kind: Released, Cause: v, Facility: fac})
		c.state = StateDisconnectInd
		s.release(c, v)
	case MsgRelease:
		v := uint8(16)
		if ie := m.Get(IECause); ie != nil {
			if cc, err := ParseCause(ie); err == nil {
				v = cc.Value
			}
		}
		s.finish(c, Event{Kind: Released, Cause: v, Facility: fac})
		s.send(c, MsgReleaseComplete)
		s.drop(c)
	case MsgReleaseComplete:
		v := uint8(16)
		if ie := m.Get(IECause); ie != nil {
			if cc, err := ParseCause(ie); err == nil {
				v = cc.Value
			}
		}
		s.finish(c, Event{Kind: Released, Cause: v, Facility: fac})
		s.drop(c)
	case MsgStatusEnquiry:
		s.send(c, MsgStatus, cause(30), IE{IECallState, []byte{byte(c.state)}})
	case MsgStatus:
		if st := m.Get(IECallState); len(st) == 1 && st[0]&0x3f == 0 {
			// The far end has no call: end it here too.
			s.finish(c, Event{Kind: Released, Cause: 41})
			s.drop(c)
		}
	}
}

// onSetup takes an incoming call. The lock is held.
func (s *Span) onSetup(m Message) {
	st := Setup{}
	var err error
	ie := m.Get(IEBearer)
	if ie == nil {
		s.reply(m, MsgReleaseComplete, cause(96)) // mandatory information element is missing
		return
	}
	if st.Bearer, err = ParseBearer(ie); err != nil {
		s.reply(m, MsgReleaseComplete, cause(100))
		return
	}
	if ie := m.Get(IECalled); ie != nil {
		if st.Called, err = ParseNumber(ie); err != nil {
			s.reply(m, MsgReleaseComplete, cause(100))
			return
		}
	}
	if ie := m.Get(IECalling); ie != nil {
		if n, err := ParseNumber(ie); err == nil {
			st.Calling = &n
		}
	}
	st.Facility = m.Get(IEFacility)
	if ie := m.Get(IELowLayer); ie != nil {
		// An optional element: a bad one is ignored.
		if ll, err := ParseBearer(ie); err == nil {
			st.LowLayer = &ll
		}
	}
	want := Channel{}
	if ie := m.Get(IEChannel); ie != nil {
		if want, err = ParseChannel(ie); err != nil {
			s.reply(m, MsgReleaseComplete, cause(100))
			return
		}
	}
	if want.DChannel {
		c := s.newCall(key{m.CR, false}, st, 0)
		c.Signal, c.state = true, StateInProceeding
		go s.incoming(c)
		return
	}
	ch := want.Number
	if ch != 0 && (!s.valid(ch) || s.busy[ch] != nil) {
		other := s.busy[ch]
		switch {
		case other != nil && !s.cfg.Network && other.local && other.state == StateInitiated && s.valid(ch):
			// Glare: the network side keeps the channel. The call of
			// D-PBX ends; the network refuses its SETUP.
			s.finish(other, Event{Kind: Glare})
			delete(s.busy, ch)
			other.Channel = 0
		case want.Exclusive:
			s.reply(m, MsgReleaseComplete, cause(44)) // requested channel not available
			return
		default:
			ch = 0
		}
	}
	if ch == 0 {
		if ch = s.free(); ch == 0 {
			s.reply(m, MsgReleaseComplete, cause(34)) // no circuit available
			return
		}
	}
	st.Channel = ch
	c := s.newCall(key{m.CR, false}, st, ch)
	c.state = StateInProceeding
	s.send(c, MsgCallProceeding, s.channelIE(ch))
	go s.incoming(c)
}

// global processes a message with the global call reference.
func (s *Span) global(m Message) {
	if m.Type != MsgRestart {
		return
	}
	var chans []int
	class := byte(0x87)
	if ri := m.Get(IERestart); len(ri) == 1 {
		class = ri[0]
	}
	if class&7 == 0 { // the indicated channels
		if ie := m.Get(IEChannel); ie != nil {
			if ch, err := ParseChannel(ie); err == nil && ch.Number != 0 {
				chans = []int{ch.Number}
			}
		}
	} else {
		chans = s.cfg.Channels
	}
	for _, ch := range chans {
		if c := s.busy[ch]; c != nil {
			s.finish(c, Event{Kind: Released, Cause: 41})
			s.drop(c)
		}
	}
	var ies []IE
	if ie := m.Get(IEChannel); ie != nil {
		ies = append(ies, IE{IEChannel, append([]byte(nil), ie...)})
	}
	ies = append(ies, IE{IERestart, []byte{class}})
	s.reply(m, MsgRestartAck, ies...)
}

// Calls returns the number of calls in progress and the B channels in
// use.
func (s *Span) Calls() (calls int, channels []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.busy {
		channels = append(channels, ch)
	}
	return len(s.calls), channels
}

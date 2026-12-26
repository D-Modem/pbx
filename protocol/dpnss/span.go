package dpnss

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// Config is the configuration of the call control of a line.
type Config struct {
	// A tells that D-PBX is PBX A and end X of each channel. The other
	// PBX must be B and Y. A takes the first free channels, B the last
	// ones, and A keeps a channel that both ends take at the same time
	// (ND1301 section 5, 3.7.1).
	A bool
	// Channels are the real channels: the timeslots of the traffic
	// channels, for example 1 to 15 and 17 to 31.
	Channels []int
	ULaw     bool // the traffic channels use µ-law (T1); else A-law
	// Open opens the D channel. Run opens it again 5 seconds after a
	// failure.
	Open func() (Transport, error)
	// Link has the timers of the data link; A, Channels and Log come
	// from this configuration.
	Link LinkConfig
	Log  *slog.Logger
}

// Divert is a type of diversion (ND1301 section 11).
type Divert uint8

// The diversions.
const (
	DivertNone      Divert = iota
	DivertImmediate        // call forwarding unconditional
	DivertBusy             // call forwarding on busy
	DivertNoReply          // call forwarding on no reply
)

// The strings of the diversions: the diverting party in the ISRM of the
// new call (DVG) and the new destination in the NAM (DVT).
var (
	dvg = map[Divert]string{DivertImmediate: IDDVGI, DivertBusy: IDDVGB, DivertNoReply: IDDVGR}
	dvt = map[Divert]string{DivertImmediate: IDDVTI, DivertBusy: IDDVTB, DivertNoReply: IDDVTR}
)

// lookup returns the diversion of a string identifier.
func lookup(m map[Divert]string, id string) Divert {
	for d, x := range m {
		if x == id {
			return d
		}
	}
	return DivertNone
}

// Setup is the request of a call: the selection block of the ISRM.
type Setup struct {
	Called   string // the destination digits
	Calling  string // the originating line identity (OLI); "" for none
	Name     string // the name of the caller (TEXT, type name); "" for none
	Diverted string // the party that forwarded the call (DVG); "" for none
	Divert   Divert // the type of the diversion
	// Strings are all the strings of a received ISRM.
	Strings []String
}

// EventKind is the kind of a call event.
type EventKind uint8

// The call events.
const (
	Ringing  EventKind = iota + 1 // NAM: the called party rings
	Answered                      // CCM
	Released                      // CRM, or a failure; Cause tells why
	Glare                         // the other PBX took the channel at the same time; try another one
	Diverted                      // NAM with a divert string: call Target instead
)

// Event is a change of a call.
type Event struct {
	Kind   EventKind
	Cause  uint8  // the Q.850 cause of Released
	Target string // the new destination of Diverted
	Divert Divert // the type of the diversion of Diverted
}

// The states of a call.
const (
	stCollecting = iota + 1 // an incoming ISRM(I) waits for the SSRMs
	stIncoming              // an incoming call, before NAM
	stAlerted               // NAM sent
	stOutgoing              // ISRM sent, before NAM
	stRinging               // NAM received
	stActive                // CCM sent or received
	stClearing              // CRM sent; CIM expected
)

// The timers of the call control.
const (
	tDigits = 4 * time.Second  // the wait for the next SSRM of an incoming call
	tClear  = 10 * time.Second // the wait for the CIM
	tBar    = 4 * time.Second  // a channel stays barred after MNU (section 5, 4.1.2)
	tQuiet  = 10 * time.Second // a late CIM after this time gets an answer
)

// Call is one call on a real channel.
type Call struct {
	Setup    Setup
	Channel  int
	Outgoing bool

	s     *Span
	sel   string // the selection block of an incoming call
	state int
	gen   uint64 // changes at each timer start, to stop old timers
	ended bool
	ev    chan Event
	done  chan struct{}
}

// Events returns the events of the call.
func (c *Call) Events() <-chan Event { return c.ev }

// Done is closed when the call ends for its user.
func (c *Call) Done() <-chan struct{} { return c.done }

// Alert sends NAM on an incoming call, with the called line category
// and identity.
func (c *Call) Alert() {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if !c.ended && c.state == stIncoming {
		c.alert()
	}
}

// alert sends NAM. The lock is held.
func (c *Call) alert() {
	c.state = stAlerted
	f := field([]String{{ID: IDCLCOrd}, {ID: IDCLI, Params: []string{c.Setup.Called}}}, "")
	if c.Setup.Called == "" || len(f) >= maxInfo {
		f = field([]String{{ID: IDCLCOrd}}, "") // no room for the called line identity
	}
	c.s.send(c.Channel, Msg{Type: NAM, Field: f})
}

// Answer sends CCM on an incoming call, after NAM if the call did not
// ring.
func (c *Call) Answer() {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if c.ended || (c.state != stIncoming && c.state != stAlerted) {
		return
	}
	if c.state == stIncoming {
		c.alert()
	}
	c.state = stActive
	c.s.send(c.Channel, Msg{Type: CCM})
}

// Release ends the call with CRM and frees the channel after the CIM.
//
//   - v: the Q.850 cause, for example 16 (normal clearing).
func (c *Call) Release(v uint8) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if c.ended {
		return
	}
	c.s.finish(c, Event{Kind: Released, Cause: v})
	c.s.clear(c, CauseOf(v), "")
}

// Span runs the call control of one DPNSS line.
type Span struct {
	cfg      Config
	incoming func(*Call)

	mu    sync.Mutex
	link  *Link
	busy  map[int]*Call     // the channels in use
	bar   map[int]time.Time // the channels that are barred until a time
	quiet map[int]time.Time // the channels that ignore a late CIM until a time
}

// NewSpan makes the call control of a line.
//
//   - incoming: takes each new incoming call, in a new goroutine.
func NewSpan(cfg Config, incoming func(*Call)) *Span {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	cfg.Link.A, cfg.Link.Channels, cfg.Link.Log = cfg.A, cfg.Channels, cfg.Log
	return &Span{cfg: cfg, incoming: incoming, busy: make(map[int]*Call),
		bar: make(map[int]time.Time), quiet: make(map[int]time.Time)}
}

// Run opens the D channel and runs the line until ctx ends.
func (s *Span) Run(ctx context.Context) {
	for ctx.Err() == nil {
		t, err := s.cfg.Open()
		if err != nil {
			s.cfg.Log.Warn("dpnss: D channel", "err", err)
			sleep(ctx, 5*time.Second)
			continue
		}
		l := NewLink(t, s.cfg.Link)
		s.mu.Lock()
		s.link = l
		s.mu.Unlock()
		errc := make(chan error, 1)
		go func() { errc <- l.Run(ctx) }()
		s.serve(l)
		if err := <-errc; err != nil && ctx.Err() == nil {
			s.cfg.Log.Warn("dpnss: D channel ended", "err", err)
		}
		s.mu.Lock()
		s.link = nil
		for _, c := range s.busy {
			s.finish(c, Event{Kind: Released, Cause: 41})
			s.drop(c)
		}
		s.mu.Unlock()
		sleep(ctx, 5*time.Second)
	}
}

// sleep waits for d or the end of ctx.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// serve processes the indications of a link until it ends.
func (s *Span) serve(l *Link) {
	for {
		select {
		case ind := <-l.Indications():
			s.mu.Lock()
			s.handle(ind)
			s.mu.Unlock()
		case <-l.Done():
			return
		}
	}
}

// ErrNoChannel tells that all the channels are in use.
var ErrNoChannel = errors.New("dpnss: no free channel")

// ErrDown tells that the D channel is not open.
var ErrDown = errors.New("dpnss: the D channel is not open")

// Originate starts an outgoing call on a free channel.
func (s *Span) Originate(st Setup) (*Call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.link == nil {
		return nil, ErrDown
	}
	ch := s.free()
	if ch == 0 {
		return nil, ErrNoChannel
	}
	c := s.newCall(ch, st, true)
	c.state = stOutgoing
	strs := []String{{ID: IDCLCOrd}}
	if st.Calling != "" {
		strs = append(strs, String{ID: IDCLI, Params: []string{st.Calling}})
	}
	if st.Name != "" {
		strs = append(strs, String{ID: IDText, Params: []string{EncodeText(st.Name), TextName}})
	}
	if id, ok := dvg[st.Divert]; ok && st.Diverted != "" {
		strs = append(strs, String{ID: id, Params: []string{st.Diverted}})
	}
	sic := byte(SICSpeechALaw)
	if s.cfg.ULaw {
		sic = SICSpeechULaw
	}
	for _, m := range selection(sic, strs, st.Called) {
		s.send(ch, m)
	}
	return c, nil
}

// selection makes the ISRM of a call: an ISRM(C), or an ISRM(I) and
// SSRMs when the selection block does not fit in one message. A string
// is never split; the digits can be.
func selection(sic byte, strs []String, digits string) []Msg {
	msgs := []Msg{{Type: ISRMC, SIC: []byte{sic}}}
	room := func() int { m := msgs[len(msgs)-1]; return maxInfo - len(m.Append(nil)) }
	add := func(text string) {
		if len(text) > room() {
			msgs = append(msgs, Msg{Type: SSRMC})
		}
		msgs[len(msgs)-1].Field += text
	}
	for _, x := range strs {
		add(string(x.Append(nil)))
	}
	for digits != "" {
		n := min(room(), len(digits))
		if n == 0 {
			msgs = append(msgs, Msg{Type: SSRMC})
			continue
		}
		msgs[len(msgs)-1].Field += digits[:n]
		digits = digits[n:]
	}
	if len(msgs) > 1 {
		msgs[0].Type = ISRMI
		for i := 1; i < len(msgs)-1; i++ {
			msgs[i].Type = SSRMI
		}
	}
	return msgs
}

// field joins strings and digits into a field.
func field(strs []String, digits string) string {
	var b []byte
	for _, x := range strs {
		b = x.Append(b)
	}
	return string(append(b, digits...))
}

// free returns a free channel, or 0. PBX A takes the first one, PBX B
// the last one. The lock is held.
func (s *Span) free() int {
	chans := s.cfg.Channels
	if !s.cfg.A {
		chans = slices.Clone(chans)
		slices.Reverse(chans)
	}
	now := time.Now()
	for _, ch := range chans {
		if s.busy[ch] == nil && now.After(s.bar[ch]) {
			return ch
		}
	}
	return 0
}

// send sends a message on a real channel. The lock is held.
func (s *Span) send(ch int, m Msg) {
	s.sendDLC(DLC{Channel: ch}, m)
}

// sendDLC sends a message on a DLC. The lock is held.
func (s *Span) sendDLC(d DLC, m Msg) {
	if s.link == nil {
		return
	}
	if err := s.link.Send(d, m.Append(nil)); err != nil {
		s.cfg.Log.Debug("dpnss: send", "dlc", d, "err", err)
	}
}

// newCall records a call. The lock is held.
func (s *Span) newCall(ch int, st Setup, out bool) *Call {
	c := &Call{s: s, Setup: st, Channel: ch, Outgoing: out, ev: make(chan Event, 8), done: make(chan struct{})}
	s.busy[ch] = c
	return c
}

// drop forgets a call and frees its channel. The lock is held.
func (s *Span) drop(c *Call) {
	c.gen++
	if s.busy[c.Channel] == c {
		delete(s.busy, c.Channel)
		s.quiet[c.Channel] = time.Now().Add(tQuiet)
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

// post gives an event to the user of a call. The lock is held.
func (c *Call) post(ev Event) {
	select {
	case c.ev <- ev:
	default:
	}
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

// clear sends CRM and waits for the CIM. The lock is held.
//
//   - field: the indication field of the CRM; "" for none.
func (s *Span) clear(c *Call, cause Cause, field string) {
	c.state = stClearing
	s.send(c.Channel, Msg{Type: CRM, Cause: cause, Field: field})
	s.timer(c, tClear, func() { s.drop(c) })
}

// handle processes one indication of the data link. The lock is held.
func (s *Span) handle(ind Indication) {
	if ind.DLC.Virtual {
		s.virtual(ind)
		return
	}
	ch := ind.DLC.Channel
	c := s.busy[ch]
	if ind.Kind != Message {
		// The DLC was reset or failed: the call cannot continue.
		if c != nil {
			s.finish(c, Event{Kind: Released, Cause: 41})
			s.drop(c)
		}
		return
	}
	m, err := ParseMsg(ind.Msg)
	if err != nil {
		s.cfg.Log.Debug("dpnss: message dropped", "dlc", ind.DLC, "err", err)
		return
	}
	switch {
	case m.Type == CRM:
		s.onClear(ch, c, m)
	case m.Type == ISRMC || m.Type == ISRMI:
		s.onISRM(ch, c, m)
	case c == nil:
		// Section 5, 4.1.2: an unexpected message on an idle channel.
		if time.Now().Before(s.quiet[ch]) {
			return
		}
		s.send(ch, Msg{Type: CRM, Cause: CauseMNU})
		s.bar[ch] = time.Now().Add(tBar)
		s.quiet[ch] = s.bar[ch]
	case m.Type == SSRMI || m.Type == SSRMC:
		if c.state == stCollecting {
			c.sel += m.Field
			if m.Type == SSRMC {
				s.route(c)
			} else {
				s.timer(c, tDigits, func() { s.route(c) })
			}
		}
	case m.Type == NAM && c.state == stOutgoing:
		c.state = stRinging
		strs, _, _ := ParseField(m.Field)
		for _, x := range strs {
			if d := lookup(dvt, x.ID); d != DivertNone && x.Param(0) != "" {
				c.post(Event{Kind: Diverted, Target: x.Param(0), Divert: d})
				return
			}
		}
		c.post(Event{Kind: Ringing})
	case m.Type == CCM && (c.state == stOutgoing || c.state == stRinging):
		c.state = stActive
		c.post(Event{Kind: Answered})
	}
}

// onClear processes CRM or CIM. The lock is held.
func (s *Span) onClear(ch int, c *Call, m Msg) {
	switch {
	case c != nil && c.state == stClearing:
		// The CIM, or a CRM that crossed ours: the channel is free.
		s.drop(c)
	case c != nil:
		s.send(ch, Msg{Type: CIM, Cause: m.Cause})
		s.finish(c, Event{Kind: Released, Cause: m.Cause.Q850()})
		s.drop(c)
	case time.Now().After(s.quiet[ch]):
		// A CRM on an idle channel: confirm that it is free. A late
		// CIM is ignored.
		s.send(ch, Msg{Type: CIM, Cause: m.Cause})
	}
}

// onISRM processes an incoming call request. The lock is held.
func (s *Span) onISRM(ch int, c *Call, m Msg) {
	if c != nil {
		if c.state != stOutgoing || s.cfg.A {
			return // end X keeps its call (section 5, 3.7.1)
		}
		s.finish(c, Event{Kind: Glare})
		delete(s.busy, ch)
	}
	in := s.newCall(ch, Setup{}, false)
	in.sel = m.Field
	if len(m.SIC) != 1 || (m.SIC[0] != SICSpeechALaw && m.SIC[0] != SICSpeechULaw) {
		s.clear(in, CauseSI, "") // only telephony
		return
	}
	if m.Type == ISRMI {
		in.state = stCollecting
		s.timer(in, tDigits, func() { s.route(in) })
		return
	}
	s.route(in)
}

// route reads the complete selection block of an incoming call and
// gives the call to D-PBX. The lock is held.
func (s *Span) route(c *Call) {
	if c.state != stCollecting && c.state != 0 {
		return
	}
	c.gen++
	strs, digits, err := ParseField(c.sel)
	if err != nil {
		s.clear(c, CauseSNU, "")
		return
	}
	for _, x := range strs {
		if !known[x.Number()] && x.MandatoryAtEnd() {
			s.clear(c, CauseSNU, field([]String{{ID: IDSNU, Params: []string{x.ID}}}, ""))
			return
		}
	}
	c.Setup = readSetup(strs, digits)
	c.state = stIncoming
	go s.incoming(c)
}

// virtual answers a call on a virtual channel: D-PBX has no service
// on virtual calls. The lock is held.
func (s *Span) virtual(ind Indication) {
	m, err := ParseMsg(ind.Msg)
	if ind.Kind != Message || err != nil {
		return
	}
	if m.Type == ISRMC || m.Type == ISRMI {
		s.sendDLC(ind.DLC, Msg{Type: CRM, Cause: CauseSU})
	}
}

// known are the string numbers that D-PBX knows, or can ignore at an
// end PBX.
var known = map[string]bool{
	"1": true, "2": true, "3": true, "4": true, "5": true, "6": true, "7": true,
	"18": true, "19": true, "29": true, "37": true, "38": true, "39": true,
	"46": true, "50": true, "51": true, "53": true, "58": true, "59": true,
	"100": true, "154": true, "248": true,
}

// readSetup reads the selection block of an incoming call.
func readSetup(strs []String, digits string) Setup {
	st := Setup{Called: digits, Strings: strs}
	for _, x := range strs {
		switch x.ID {
		case IDCLI:
			st.Calling = digitsOf(x.Param(0))
		case IDText:
			if t := x.Param(1); t == "" || t == TextName {
				st.Name = DecodeText(x.Param(0))
			}
		default:
			if d := lookup(dvg, x.ID); d != DivertNone {
				st.Diverted, st.Divert = digitsOf(x.Param(0)), d
			}
		}
	}
	return st
}

// digitsOf returns the digits at the end of a field, or the digits of
// a parameter.
func digitsOf(f string) string {
	_, d, err := ParseField(f)
	if err != nil {
		return ""
	}
	return d
}

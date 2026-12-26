package q931

// EventKind is the kind of a call event.
type EventKind uint8

// The call events.
const (
	Ringing  EventKind = iota + 1 // ALERTING
	Progress                      // PROGRESS: tones or announcements in the B channel
	Answered                      // CONNECT
	Released                      // DISCONNECT, RELEASE or RELEASE COMPLETE; Cause tells why
	Glare                         // the network took the B channel of an outgoing call; try again
	Facility                      // FACILITY: Event.Facility has the components
)

// Event is a change of a call.
type Event struct {
	Kind  EventKind
	Cause uint8 // the Q.850 cause of Released
	// Facility is the content of the facility element of the message,
	// or nil (Q.932).
	Facility []byte
}

// Call is one call on a span.
type Call struct {
	Setup    Setup
	Channel  int  // the B channel
	Outgoing bool // D-PBX sent the SETUP
	Register bool // a REGISTER: a call reference with no B channel (Q.932)
	// Signal is a SETUP with no B channel: a call independent
	// signalling connection for a supplementary service (ECMA-165), for
	// example a message waiting indication on a QSIG line.
	Signal bool

	s       *Span
	cr      uint16
	local   bool
	state   State
	gen     uint64 // changes at each timer start, to stop old timers
	retried bool   // SETUP was sent again
	setup   []IE   // the elements of the SETUP, to send it again
	ended   bool
	ev      chan Event
	done    chan struct{}
}

// post gives an event to the reader. The span lock is held.
func (c *Call) post(ev Event) {
	select {
	case c.ev <- ev:
	default:
	}
}

// Events returns the events of the call.
func (c *Call) Events() <-chan Event { return c.ev }

// Done is closed when the call ends for its user.
func (c *Call) Done() <-chan struct{} { return c.done }

// Alert sends ALERTING on an incoming call.
func (c *Call) Alert() {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if c.ended || c.local || c.state != StateInProceeding {
		return
	}
	c.state = StateReceived
	c.s.send(c, MsgAlerting)
}

// Answer sends CONNECT on an incoming call.
func (c *Call) Answer() {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if c.ended || c.local || (c.state != StateInProceeding && c.state != StateReceived) {
		return
	}
	c.state = StateConnectReq
	c.s.send(c, MsgConnect)
	if c.s.cfg.Network {
		// The network side does not wait for CONNECT ACKNOWLEDGE.
		c.state = StateActive
		c.s.send(c, MsgConnectAck)
	}
}

// SendFacility sends FACILITY with a facility element (Q.932).
//
//   - fac: the content of the facility element.
func (c *Call) SendFacility(fac []byte) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if !c.ended {
		c.s.send(c, MsgFacility, IE{IEFacility, fac})
	}
}

// ReleaseFacility is Release with a facility element in the
// DISCONNECT, for example the offer of call completion.
//
//   - v: the Q.850 cause.
//   - fac: the content of the facility element; nil for none.
func (c *Call) ReleaseFacility(v uint8, fac []byte) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if c.ended {
		return
	}
	c.s.finish(c, Event{Kind: Released, Cause: v})
	c.state = StateDisconnectReq
	ies := []IE{cause(v)}
	if fac != nil {
		ies = append(ies, IE{IEFacility, fac})
	}
	c.s.send(c, MsgDisconnect, ies...)
	c.s.timer(c, T305, func() { c.s.release(c, v) })
}

// Release ends the call with DISCONNECT, and frees the B channel after
// RELEASE and RELEASE COMPLETE.
//
//   - v: the Q.850 cause, for example 16 (normal clearing).
func (c *Call) Release(v uint8) { c.ReleaseFacility(v, nil) }

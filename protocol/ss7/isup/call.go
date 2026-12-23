package isup

// EventKind is the kind of a call event.
type EventKind uint8

// The call events.
const (
	Ringing     EventKind = iota + 1 // ACM or CPG alerting
	Answered                         // ANM or CON
	Released                         // REL, reset, or a timer; Cause tells why
	DualSeizure                      // the far end took the circuit of an outgoing call; try another
)

// Event is a change of a call.
type Event struct {
	Kind  EventKind
	Cause uint8 // the Q.850 cause of Released
}

// Call is one call on a circuit.
type Call struct {
	CIC      uint16
	Setup    Setup // the IAM
	Outgoing bool  // D-PBX sent the IAM

	g       *Group
	c       *circuit
	ev      chan Event
	done    chan struct{}
	ringing bool // ACM or CPG received, or ACM sent
	answer  bool // ANM or CON sent
}

// post gives an event to the reader. The group lock is held. Events
// after the buffer is full are dropped; Released also closes Done.
func (c *Call) post(ev Event) {
	if ev.Kind == 0 {
		return
	}
	select {
	case c.ev <- ev:
	default:
	}
}

// Events returns the events of the call.
func (c *Call) Events() <-chan Event { return c.ev }

// Done is closed when the call ends.
func (c *Call) Done() <-chan struct{} { return c.done }

// live tells if the call still has its circuit. The group lock is held.
func (c *Call) live() bool { return c.c.call == c }

// Alert sends ACM on an incoming call: the far end hears ringing.
func (c *Call) Alert() error {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if !c.live() || c.Outgoing || c.ringing || c.answer {
		return nil
	}
	c.ringing = true
	return c.g.sendMsg(NewACM(c.CIC))
}

// Answer sends ANM, or CON if there was no ACM, on an incoming call.
func (c *Call) Answer() error {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if !c.live() || c.Outgoing || c.answer {
		return nil
	}
	c.answer = true
	c.c.st = answered
	if c.ringing {
		return c.g.sendMsg(Simple(c.CIC, ANM))
	}
	return c.g.sendMsg(Message{CIC: c.CIC, Type: CON, Fixed: []byte{0x16, 0x14}})
}

// Release ends the call with REL. The circuit is free after RLC.
//
//   - cause: the Q.850 cause, for example 16 (normal clearing).
func (c *Call) Release(cause uint8) {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if !c.live() {
		return
	}
	c.g.release(c.c, cause, Event{Kind: Released, Cause: cause})
}

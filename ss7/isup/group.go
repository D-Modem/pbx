package isup

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// The timers of the call control (Q.764 annex A), as variables for the
// tests.
var (
	T7    = 30 * time.Second // wait for ACM after IAM
	T1    = 10 * time.Second // send REL again while there is no RLC
	T5    = time.Minute      // stop sending REL; reset the circuit
	Reset = 10 * time.Second // send GRS or RSC again while there is no answer
)

// maxGroup is the most circuits that one group message covers.
const maxGroup = 32

// The errors of Originate.
var (
	ErrNoCircuit   = errors.New("isup: no free circuit")
	ErrDualSeizure = errors.New("isup: the far end took the circuit at the same time")
)

// Sender sends an encoded ISUP message to the far end of a group.
//
//   - sls: the signalling link selection, from the CIC.
type Sender func(sls uint8, data []byte) error

// state is the call control state of a circuit.
type state uint8

const (
	idle      state = iota
	outgoing        // IAM sent
	incoming        // IAM received
	answered        // ANM or CON sent or received
	releasing       // REL sent; waiting for RLC
	resetting       // GRS or RSC sent; waiting for GRA or RLC
)

// circuit is one bearer circuit.
type circuit struct {
	cic           uint16
	st            state
	remoteBlocked bool // the far end blocked the circuit
	localBlocked  bool // D-PBX blocked the circuit
	group         bool // the reset is a group reset (GRS), not RSC
	call          *Call
	gen           uint64 // changes at each timer start, to stop old timers
	relSince      time.Time
}

// GroupConfig is the configuration of a circuit group.
type GroupConfig struct {
	First uint16 // the first CIC
	Count int    // the number of circuits, CIC First to First+Count-1
	// Controls tells if D-PBX takes even CICs first at dual seizure:
	// true when the local point code is higher than the far end.
	Controls bool
}

// Group runs the call control of the circuits to one far end.
type Group struct {
	cfg      GroupConfig
	send     Sender
	incoming func(*Call)
	log      *slog.Logger

	mu   sync.Mutex
	cs   []*circuit
	next int // the first circuit to try for the next outgoing call
}

// NewGroup makes a circuit group. All circuits start in reset: Start
// sends GRS.
//
//   - send: sends the messages to the far end.
//   - incoming: takes each new incoming call, in a new goroutine.
func NewGroup(cfg GroupConfig, send Sender, incoming func(*Call), log *slog.Logger) *Group {
	if log == nil {
		log = slog.Default()
	}
	g := &Group{cfg: cfg, send: send, incoming: incoming, log: log}
	for i := range cfg.Count {
		g.cs = append(g.cs, &circuit{cic: cfg.First + uint16(i), st: resetting, group: true})
	}
	return g
}

// Start resets the circuits, and sends GRS and RSC again until the far
// end answers, until ctx ends.
func (g *Group) Start(ctx context.Context) {
	g.resend()
	t := time.NewTicker(Reset)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			g.mu.Lock()
			for _, c := range g.cs {
				if c.call != nil {
					g.finish(c, Event{Kind: Released, Cause: 41})
				}
			}
			g.mu.Unlock()
			return
		case <-t.C:
			g.resend()
		}
	}
}

// resend sends GRS for each block of circuits in group reset, and RSC
// for each circuit in single reset.
func (g *Group) resend() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for at := 0; at < len(g.cs); at += maxGroup {
		end := min(at+maxGroup, len(g.cs))
		blk := g.cs[at:end]
		pending := false
		for _, c := range blk {
			if c.st == resetting && c.group {
				pending = true
			}
		}
		switch {
		case !pending:
		case len(blk) == 1:
			g.sendMsg(Simple(blk[0].cic, RSC))
		default:
			// A GRS resets all circuits of the block, also the ones
			// with calls.
			for _, c := range blk {
				g.reset(c, true)
			}
			g.sendMsg(GroupMsg(blk[0].cic, GRS, len(blk), nil, false))
		}
	}
	for _, c := range g.cs {
		if c.st == resetting && !c.group {
			g.sendMsg(Simple(c.cic, RSC))
		}
	}
}

// reset ends the call of a circuit and puts it in reset.
func (g *Group) reset(c *circuit, group bool) {
	if c.call != nil {
		g.finish(c, Event{Kind: Released, Cause: 41})
	}
	c.st, c.group = resetting, group
	c.gen++
}

// sendMsg encodes and sends a message. The lock is held.
func (g *Group) sendMsg(m Message) error {
	b, err := m.Append(nil)
	if err != nil {
		return err
	}
	err = g.send(uint8(m.CIC&0x0f), b)
	if err != nil {
		g.log.Debug("isup: send", "type", m.Type, "cic", m.CIC, "err", err)
	}
	return err
}

// circuit returns the circuit of a CIC, or nil.
func (g *Group) circuit(cic uint16) *circuit {
	if cic < g.cfg.First || int(cic-g.cfg.First) >= len(g.cs) {
		return nil
	}
	return g.cs[cic-g.cfg.First]
}

// controls tells if D-PBX keeps its call at dual seizure on a CIC: the
// exchange with the higher point code controls the even CICs (Q.764
// 2.9.1.4).
func (g *Group) controls(cic uint16) bool { return g.cfg.Controls == (cic%2 == 0) }

// Originate takes a free circuit and sends an IAM. Read the events of
// the call to know when it rings, answers or ends.
func (g *Group) Originate(s Setup) (*Call, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.free()
	if c == nil {
		return nil, ErrNoCircuit
	}
	m, err := NewIAM(c.cic, s)
	if err != nil {
		return nil, err
	}
	call := g.newCall(c, s, true)
	if err := g.sendMsg(m); err != nil {
		c.call, c.st = nil, idle
		return nil, err
	}
	c.st = outgoing
	gen := g.arm(c)
	time.AfterFunc(T7, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if c.gen == gen && c.st == outgoing && c.call == call && !call.ringing {
			g.release(c, 102, Event{Kind: Released, Cause: 102}) // recovery on timer expiry
		}
	})
	return call, nil
}

// free returns a free circuit: first one that D-PBX controls at dual
// seizure, then any. It starts after the last circuit used.
func (g *Group) free() *circuit {
	n := len(g.cs)
	for _, own := range []bool{true, false} {
		for i := range n {
			c := g.cs[(g.next+i)%n]
			if c.st == idle && !c.remoteBlocked && !c.localBlocked && (!own || g.controls(c.cic)) {
				g.next = (g.next + i + 1) % n
				return c
			}
		}
	}
	return nil
}

// arm starts a new timer generation for a circuit and returns it.
func (g *Group) arm(c *circuit) uint64 {
	c.gen++
	return c.gen
}

// newCall makes a call on a circuit. The lock is held.
func (g *Group) newCall(c *circuit, s Setup, out bool) *Call {
	call := &Call{g: g, c: c, CIC: c.cic, Setup: s, Outgoing: out, ev: make(chan Event, 4), done: make(chan struct{})}
	c.call = call
	return call
}

// finish ends the call of a circuit with an event. The lock is held.
func (g *Group) finish(c *circuit, ev Event) {
	call := c.call
	if call == nil {
		return
	}
	c.call = nil
	call.post(ev)
	close(call.done)
}

// release sends REL, ends the call with ev, and sends REL again until
// RLC comes. After T5, it resets the circuit. The lock is held.
func (g *Group) release(c *circuit, cause uint8, ev Event) {
	g.finish(c, ev)
	c.st, c.relSince = releasing, time.Now()
	g.sendMsg(NewREL(c.cic, cause))
	gen := g.arm(c)
	var again func()
	again = func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if c.gen != gen || c.st != releasing {
			return
		}
		if time.Since(c.relSince) >= T5 {
			g.log.Warn("isup: no RLC; reset of the circuit", "cic", c.cic)
			g.reset(c, false)
			g.sendMsg(Simple(c.cic, RSC))
			return
		}
		g.sendMsg(NewREL(c.cic, cause))
		time.AfterFunc(T1, again)
	}
	time.AfterFunc(T1, again)
}

// Handle processes a message from the far end.
func (g *Group) Handle(m Message) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.circuit(m.CIC)
	if c == nil {
		if m.Type != UCIC {
			g.sendMsg(Simple(m.CIC, UCIC))
		}
		return
	}
	switch m.Type {
	case IAM:
		g.onIAM(c, m)
	case ACM, CPG:
		if call := c.call; call != nil && call.Outgoing && c.st == outgoing {
			if m.Type == CPG && (len(m.Fixed) < 1 || m.Fixed[0]&0x7f > EventProgress) {
				return
			}
			call.ringing = true
			call.post(Event{Kind: Ringing})
		}
	case ANM, CON:
		if call := c.call; call != nil && call.Outgoing && c.st == outgoing {
			c.st = answered
			g.arm(c)
			call.post(Event{Kind: Answered})
		}
	case REL:
		cause := uint8(16)
		if len(m.Variable) == 1 {
			if cc, err := ParseCause(m.Variable[0]); err == nil {
				cause = cc.Value
			}
		}
		g.finish(c, Event{Kind: Released, Cause: cause})
		g.sendMsg(Simple(c.cic, RLC))
		if c.st != resetting {
			c.st = idle
			g.arm(c)
		}
	case RLC:
		switch c.st {
		case releasing:
			c.st = idle
		case resetting:
			if !c.group {
				c.st = idle
			}
		case idle:
		default:
			g.finish(c, Event{Kind: Released, Cause: 41})
			c.st = idle
		}
		g.arm(c)
	case RSC:
		g.finish(c, Event{Kind: Released, Cause: 41})
		c.st, c.remoteBlocked = idle, false
		g.arm(c)
		g.sendMsg(Simple(c.cic, RLC))
	case GRS:
		n, _, err := ParseRange(m)
		if err != nil {
			return
		}
		st := make([]bool, n)
		for i := range n {
			if cc := g.circuit(m.CIC + uint16(i)); cc != nil {
				g.finish(cc, Event{Kind: Released, Cause: 41})
				cc.st, cc.remoteBlocked = idle, false
				g.arm(cc)
				st[i] = cc.localBlocked
			}
		}
		g.sendMsg(GroupMsg(m.CIC, GRA, n, st, false))
	case GRA:
		n, st, err := ParseRange(m)
		if err != nil {
			return
		}
		for i := range n {
			if cc := g.circuit(m.CIC + uint16(i)); cc != nil {
				if cc.st == resetting {
					cc.st = idle
					g.arm(cc)
				}
				if st != nil {
					cc.remoteBlocked = st[i]
				}
			}
		}
	case BLO, UBL:
		c.remoteBlocked = m.Type == BLO
		ack := BLA
		if m.Type == UBL {
			ack = UBA
		}
		g.sendMsg(Simple(c.cic, ack))
	case CGB, CGU:
		n, st, err := ParseRange(m)
		if err != nil || st == nil {
			return
		}
		for i := range n {
			if cc := g.circuit(m.CIC + uint16(i)); cc != nil && st[i] {
				cc.remoteBlocked = m.Type == CGB
			}
		}
		ack := CGBA
		if m.Type == CGU {
			ack = CGUA
		}
		g.sendMsg(GroupMsg(m.CIC, ack, n, st, len(m.Fixed) == 1 && m.Fixed[0]&3 == 1))
	case UCIC:
		// The far end does not have the circuit: do not use it.
		g.log.Warn("isup: the far end does not know the circuit", "cic", c.cic)
		g.finish(c, Event{Kind: Released, Cause: 47})
		c.st, c.remoteBlocked = idle, true
		g.arm(c)
	}
}

// onIAM takes an incoming call. The lock is held.
func (g *Group) onIAM(c *circuit, m Message) {
	switch c.st {
	case idle:
	case outgoing:
		if g.controls(c.cic) {
			return // D-PBX keeps its call; the far end gives up its own
		}
		g.finish(c, Event{Kind: DualSeizure})
	default:
		g.log.Info("isup: IAM on a busy circuit ignored", "cic", c.cic)
		return
	}
	c.remoteBlocked = false
	s, err := ParseIAM(m)
	if err != nil {
		c.st = idle
		g.release(c, 100, Event{}) // invalid information element contents
		return
	}
	if c.localBlocked {
		c.st = idle
		g.release(c, 41, Event{})
		return
	}
	c.st = incoming
	g.arm(c)
	call := g.newCall(c, s, false)
	go g.incoming(call)
}

// Block blocks or unblocks circuits for maintenance with CGB or CGU
// (BLO or UBL for one circuit). A blocked circuit takes no new calls;
// a call on it continues.
//
//   - first, n: the circuits first to first+n-1, in this group.
//   - on: true blocks, false unblocks.
func (g *Group) Block(first uint16, n int, on bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if n < 1 || n > maxGroup || g.circuit(first) == nil || g.circuit(first+uint16(n-1)) == nil {
		return ErrFormat
	}
	st := make([]bool, n)
	for i := range n {
		g.circuit(first + uint16(i)).localBlocked = on
		st[i] = true
	}
	switch {
	case n == 1 && on:
		return g.sendMsg(Simple(first, BLO))
	case n == 1:
		return g.sendMsg(Simple(first, UBL))
	case on:
		return g.sendMsg(GroupMsg(first, CGB, n, st, false))
	}
	return g.sendMsg(GroupMsg(first, CGU, n, st, false))
}

// Status is the state of one circuit, for the status page.
type Status struct {
	CIC           uint16
	State         string // idle, outgoing, incoming, answered, releasing, resetting
	RemoteBlocked bool
	LocalBlocked  bool
}

// stateNames are the names of the states.
var stateNames = [...]string{"idle", "outgoing", "incoming", "answered", "releasing", "resetting"}

// Circuits returns the state of each circuit.
func (g *Group) Circuits() []Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]Status, len(g.cs))
	for i, c := range g.cs {
		out[i] = Status{CIC: c.cic, State: stateNames[c.st], RemoteBlocked: c.remoteBlocked, LocalBlocked: c.localBlocked}
	}
	return out
}

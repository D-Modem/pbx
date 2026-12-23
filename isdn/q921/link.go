package q921

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"
)

// Transport carries the frames of the D channel. A frame has no flags
// and no FCS.
type Transport interface {
	ReadFrame(buf []byte) (int, error)
	WriteFrame(b []byte) error
	Close() error
}

// Config is the configuration of a data link.
type Config struct {
	Network bool // the network side; false for the user side
	// PTMP is a basic rate line with point-to-multipoint TEI
	// assignment: the user side asks the network for a TEI. Only the
	// user side supports it. Without PTMP, the TEI is 0.
	PTMP bool
	T200 time.Duration // the wait for an acknowledgement; default 1 s
	T203 time.Duration // the most idle time before a check; default 10 s
	N200 int           // the most retransmissions; default 3
	K    int           // the most unacknowledged I frames; default 7
	Log  *slog.Logger
}

// setDefaults fills in the defaults.
func (c *Config) setDefaults() {
	if c.T200 == 0 {
		c.T200 = time.Second
	}
	if c.T203 == 0 {
		c.T203 = 10 * time.Second
	}
	if c.N200 == 0 {
		c.N200 = 3
	}
	if c.K == 0 {
		c.K = 7
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
}

// ErrClosed tells that the link is closed.
var ErrClosed = errors.New("q921: link closed")

// The TEI management messages (Q.921 table 8).
const (
	teiEntity   = 0x0f
	teiRequest  = 1
	teiAssigned = 2
	teiDenied   = 3
	teiCheckReq = 4
	teiCheckRes = 5
	teiRemove   = 6
)

// Link is the data link of SAPI 0 (call control) on one D channel. One
// goroutine (Run) runs the link: it reads the frames, sends the queued
// messages and runs the timers.
type Link struct {
	t   Transport
	cfg Config

	in   chan []byte // the layer 3 messages received
	out  chan []byte // the layer 3 messages to send
	up   chan bool   // the changes of the link state
	done chan struct{}
}

// New makes a data link on a transport. Call Run to start it.
func New(t Transport, cfg Config) *Link {
	cfg.setDefaults()
	return &Link{t: t, cfg: cfg, in: make(chan []byte, 64), out: make(chan []byte, 64),
		up: make(chan bool, 8), done: make(chan struct{})}
}

// Messages returns the layer 3 messages from the far end, in order.
func (l *Link) Messages() <-chan []byte { return l.in }

// Changes returns true when the link comes up and false when it goes
// down. Changes are dropped if nobody reads them.
func (l *Link) Changes() <-chan bool { return l.up }

// Done is closed when Run returns.
func (l *Link) Done() <-chan struct{} { return l.done }

// Send queues a layer 3 message. The link sends it when it is up, in
// order, and sends it again until the far end acknowledges it.
func (l *Link) Send(msg []byte) error {
	select {
	case l.out <- msg:
		return nil
	case <-l.done:
		return ErrClosed
	}
}

// state is the state of the data link, owned by the Run goroutine.
type state struct {
	tei       uint8
	hasTEI    bool
	ri        uint16 // the reference of the TEI request
	est       bool   // multiple frame established
	awaitEst  bool   // SABME sent, waiting for UA
	recovery  bool   // timer recovery: RR with P sent, waiting for F
	vs, vr    uint8  // the send and receive state variables
	va        uint8  // the acknowledge state variable
	rc        int    // the retransmission count
	rejSent   bool
	unacked   [128][]byte
	queue     [][]byte
	t200      <-chan time.Time
	t203      <-chan time.Time
	teiTimer  <-chan time.Time
	estAgain  <-chan time.Time
	teiTries  int
	readerErr chan error
}

// mod is the modulus of the sequence numbers.
const mod = 128

// Run runs the link until ctx ends or the transport fails. It closes
// the transport.
func (l *Link) Run(ctx context.Context) error {
	defer close(l.done)
	defer l.t.Close()
	frames := make(chan []byte, 64)
	s := &state{readerErr: make(chan error, 1)}
	go l.read(frames, s.readerErr)
	if l.cfg.PTMP && !l.cfg.Network {
		l.requestTEI(s)
	} else {
		s.hasTEI = true
		l.establish(s)
	}
	for {
		select {
		case <-ctx.Done():
			if s.est {
				l.write(s, Frame{SAPI: SAPICall, Kind: DISC, Command: true, PF: true})
			}
			return ctx.Err()
		case err := <-s.readerErr:
			l.setUp(s, false)
			return err
		case b := <-frames:
			f, err := Decode(b, l.cfg.Network)
			if err != nil {
				l.cfg.Log.Debug("q921: frame dropped", "err", err)
				continue
			}
			l.frame(s, f)
		case msg := <-l.queueIn(s):
			s.queue = append(s.queue, msg)
			if !s.est && !s.awaitEst && s.hasTEI {
				l.establish(s)
			}
		case <-s.t200:
			l.onT200(s)
		case <-s.t203:
			// Idle: ask the far end for its state.
			s.t203 = nil
			l.write(s, Frame{SAPI: SAPICall, Kind: RR, Command: true, PF: true, NR: s.vr})
			s.recovery, s.rc = true, 0
			s.t200 = time.After(l.cfg.T200)
		case <-s.teiTimer:
			l.requestTEI(s)
		case <-s.estAgain:
			s.estAgain = nil
			if s.hasTEI && !s.est {
				l.establish(s)
			}
		}
		l.pump(s)
	}
}

// queueIn returns the channel of messages to send, or nil while the
// queue is full, so that the window keeps its order.
func (l *Link) queueIn(s *state) chan []byte {
	if len(s.queue) > 256 {
		return nil
	}
	return l.out
}

// read reads the frames of the transport.
func (l *Link) read(frames chan<- []byte, errs chan<- error) {
	buf := make([]byte, 1024)
	for {
		n, err := l.t.ReadFrame(buf)
		if err != nil {
			errs <- err
			return
		}
		frames <- append([]byte(nil), buf[:n]...)
	}
}

// write sends a frame with the TEI of the link.
func (l *Link) write(s *state, f Frame) {
	if f.SAPI == SAPICall {
		f.TEI = s.tei
	}
	if err := l.t.WriteFrame(f.Append(nil, l.cfg.Network)); err != nil {
		l.cfg.Log.Debug("q921: write", "err", err)
	}
}

// setUp records a change of the link state.
func (l *Link) setUp(s *state, up bool) {
	if s.est == up {
		return
	}
	s.est = up
	select {
	case l.up <- up:
	default:
	}
	l.cfg.Log.Info("q921: data link", "up", up, "tei", s.tei)
}

// establish sends SABME.
func (l *Link) establish(s *state) {
	s.awaitEst, s.rc = true, 0
	l.write(s, Frame{SAPI: SAPICall, Kind: SABME, Command: true, PF: true})
	s.t200, s.t203 = time.After(l.cfg.T200), nil
}

// reset clears the state variables at the set-up of the link. The
// unacknowledged messages go to the front of the queue again.
func (l *Link) reset(s *state) {
	var again [][]byte
	for n := s.va; n != s.vs; n = (n + 1) % mod {
		again = append(again, s.unacked[n])
		s.unacked[n] = nil
	}
	s.queue = append(again, s.queue...)
	s.vs, s.vr, s.va, s.rc = 0, 0, 0, 0
	s.recovery, s.rejSent, s.awaitEst = false, false, false
	s.t200, s.t203 = nil, time.After(l.cfg.T203)
}

// down takes the link down and tries again later.
func (l *Link) down(s *state) {
	l.setUp(s, false)
	s.awaitEst, s.t200, s.t203 = false, nil, nil
	s.estAgain = time.After(2 * time.Second)
}

// frame processes one received frame.
func (l *Link) frame(s *state, f Frame) {
	if f.SAPI == SAPIMgmt {
		if f.Kind == UI {
			l.management(s, f.Info)
		}
		return
	}
	if f.SAPI != SAPICall || !s.hasTEI || (f.TEI != s.tei && f.TEI != TEIGroup) {
		return
	}
	switch f.Kind {
	case UI:
		l.deliver(f.Info)
	case SABME:
		l.write(s, Frame{SAPI: SAPICall, Kind: UA, PF: f.PF})
		l.reset(s)
		l.setUp(s, true)
	case UA:
		if s.awaitEst {
			l.reset(s)
			l.setUp(s, true)
		}
	case DISC:
		l.write(s, Frame{SAPI: SAPICall, Kind: UA, PF: f.PF})
		l.down(s)
	case DM:
		if s.awaitEst && f.PF {
			l.down(s) // the far end refuses now; try again later
		} else if s.est && !f.PF {
			l.establish(s)
		}
	case FRMR:
		if s.est {
			l.establish(s)
		}
	case I:
		if !s.est {
			if f.PF {
				l.write(s, Frame{SAPI: SAPICall, Kind: DM, PF: true})
			}
			return
		}
		l.ack(s, f.NR)
		if f.NS == s.vr {
			s.vr = (s.vr + 1) % mod
			s.rejSent = false
			l.deliver(f.Info)
			if f.PF || len(s.queue) == 0 || l.window(s) {
				l.write(s, Frame{SAPI: SAPICall, Kind: RR, PF: f.PF, NR: s.vr})
			}
		} else if !s.rejSent {
			s.rejSent = true
			l.write(s, Frame{SAPI: SAPICall, Kind: REJ, PF: f.PF, NR: s.vr})
		}
	case RR, RNR, REJ:
		if !s.est {
			return
		}
		if f.Command && f.PF {
			l.write(s, Frame{SAPI: SAPICall, Kind: RR, PF: true, NR: s.vr})
		}
		l.ack(s, f.NR)
		if s.recovery && !f.Command && f.PF {
			// The answer to the check: send again what is not
			// acknowledged.
			s.recovery = false
			l.resend(s)
		}
		if f.Kind == REJ {
			l.resend(s)
		}
	}
}

// window tells if the send window is full.
func (l *Link) window(s *state) bool { return int((s.vs-s.va+mod)%mod) >= l.cfg.K }

// ack takes the acknowledgement of the frames before nr.
func (l *Link) ack(s *state, nr uint8) {
	// nr must be from va to vs.
	if (nr-s.va+mod)%mod > (s.vs-s.va+mod)%mod {
		l.cfg.Log.Debug("q921: bad N(R)", "nr", nr, "va", s.va, "vs", s.vs)
		return
	}
	if nr == s.va {
		return
	}
	for s.va != nr {
		s.unacked[s.va] = nil
		s.va = (s.va + 1) % mod
	}
	s.rc = 0
	if s.recovery {
		return
	}
	if s.va == s.vs {
		s.t200, s.t203 = nil, time.After(l.cfg.T203)
	} else {
		s.t200 = time.After(l.cfg.T200)
	}
}

// resend sends again the I frames from va.
func (l *Link) resend(s *state) {
	for n := s.va; n != s.vs; n = (n + 1) % mod {
		l.write(s, Frame{SAPI: SAPICall, Kind: I, Command: true, NS: n, NR: s.vr, Info: s.unacked[n]})
	}
	if s.va != s.vs {
		s.t200 = time.After(l.cfg.T200)
	}
}

// onT200 runs at the end of T200.
func (l *Link) onT200(s *state) {
	s.t200 = nil
	s.rc++
	switch {
	case s.awaitEst:
		if s.rc > l.cfg.N200 {
			l.down(s)
			return
		}
		l.write(s, Frame{SAPI: SAPICall, Kind: SABME, Command: true, PF: true})
	case s.est:
		if s.rc > l.cfg.N200 {
			l.cfg.Log.Warn("q921: no answer; the link starts again")
			l.setUp(s, false)
			l.establish(s)
			return
		}
		s.recovery = true
		l.write(s, Frame{SAPI: SAPICall, Kind: RR, Command: true, PF: true, NR: s.vr})
	default:
		return
	}
	s.t200 = time.After(l.cfg.T200)
}

// pump sends the queued messages while the window is open.
func (l *Link) pump(s *state) {
	for s.est && !s.recovery && len(s.queue) > 0 && !l.window(s) {
		msg := s.queue[0]
		s.queue = s.queue[1:]
		s.unacked[s.vs] = msg
		l.write(s, Frame{SAPI: SAPICall, Kind: I, Command: true, NS: s.vs, NR: s.vr, Info: msg})
		s.vs = (s.vs + 1) % mod
		if s.t200 == nil {
			s.t200 = time.After(l.cfg.T200)
		}
		s.t203 = nil
	}
}

// deliver gives a layer 3 message to the reader. It waits up to one
// second for a slow reader.
func (l *Link) deliver(msg []byte) {
	select {
	case l.in <- msg:
		return
	default:
	}
	t := time.NewTimer(time.Second)
	defer t.Stop()
	select {
	case l.in <- msg:
	case <-t.C:
		l.cfg.Log.Warn("q921: layer 3 is late; message dropped")
	}
}

// requestTEI asks the network for a TEI (user side, point to
// multipoint).
func (l *Link) requestTEI(s *state) {
	s.teiTries++
	if s.teiTries > 3 {
		s.teiTries = 0
		s.teiTimer = time.After(30 * time.Second)
		return
	}
	s.ri = uint16(rand.N(65536))
	l.write(s, Frame{SAPI: SAPIMgmt, TEI: TEIGroup, Kind: UI, Command: true,
		Info: []byte{teiEntity, byte(s.ri >> 8), byte(s.ri), teiRequest, TEIGroup<<1 | 1}})
	s.teiTimer = time.After(2 * time.Second)
}

// management processes a TEI management message.
func (l *Link) management(s *state, m []byte) {
	if len(m) < 5 || m[0] != teiEntity || l.cfg.Network || !l.cfg.PTMP {
		return
	}
	ri, typ, ai := uint16(m[1])<<8|uint16(m[2]), m[3], m[4]>>1
	switch typ {
	case teiAssigned:
		if !s.hasTEI && ri == s.ri {
			s.tei, s.hasTEI, s.teiTimer, s.teiTries = ai, true, nil, 0
			l.cfg.Log.Info("q921: TEI assigned", "tei", ai)
			l.establish(s)
		}
	case teiDenied:
		if !s.hasTEI && ri == s.ri {
			s.teiTimer = time.After(2 * time.Second)
		}
	case teiCheckReq:
		if s.hasTEI && (ai == s.tei || ai == TEIGroup) {
			r := uint16(rand.N(65536))
			l.write(s, Frame{SAPI: SAPIMgmt, TEI: TEIGroup, Kind: UI, Command: true,
				Info: []byte{teiEntity, byte(r >> 8), byte(r), teiCheckRes, s.tei<<1 | 1}})
		}
	case teiRemove:
		if s.hasTEI && (ai == s.tei || ai == TEIGroup) {
			l.setUp(s, false)
			s.hasTEI, s.awaitEst, s.t200, s.t203 = false, false, nil, nil
			s.teiTries = 0
			l.requestTEI(s)
		}
	}
}

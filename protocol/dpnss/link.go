package dpnss

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Transport carries the frames of the D channel, with no flags and no
// FCS: the HDLC controller of the card adds and checks them. It is the
// same interface as q921.Transport.
type Transport interface {
	ReadFrame(buf []byte) (int, error)
	WriteFrame(b []byte) error
	Close() error
}

// LinkConfig is the configuration of a data link.
type LinkConfig struct {
	// A tells that the local PBX is PBX A. The two PBXs of a line are A
	// and B by agreement.
	A bool
	// Channels are the numbers of the DLCs: a real and a virtual DLC
	// for each number.
	Channels []int
	// Repeat is the time between two transmissions of a command that
	// has no acknowledgement; default 100 ms.
	Repeat time.Duration
	// NL is the least number of retransmissions before a failure;
	// default 64. NT1 is the least time; default 500 ms (ND1301
	// section 3, 4.2.1).
	NL  int
	NT1 time.Duration
	Log *slog.Logger
}

// setDefaults fills in the defaults.
func (c *LinkConfig) setDefaults() {
	if c.Repeat == 0 {
		c.Repeat = 100 * time.Millisecond
	}
	if c.NL == 0 {
		c.NL = 64
	}
	if c.NT1 == 0 {
		c.NT1 = 500 * time.Millisecond
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
}

// IndicationKind is the kind of an indication to layer 3.
type IndicationKind uint8

// The indications.
const (
	Message IndicationKind = iota + 1 // a layer 3 message from the far end
	Reset                             // the far end reset a DLC that was in use
	Failure                           // a command got no acknowledgement; the DLC resets
)

// Indication is an event of the data link for layer 3.
type Indication struct {
	Kind IndicationKind
	DLC  DLC
	Msg  []byte // the message of Message
}

// The states of a DLC (ND1301 section 3, 4.4.2). A DLC that is not
// configured is out of service: the link ignores its frames.
const (
	stateResetAttempted = iota + 1
	stateResetComplete
	stateInfoTransfer
)

// slowRepeat is the time between two SABMRs after a reset failure. The
// DLC continues to try (ND1301 section 3, 4.4.5.1).
const slowRepeat = time.Second

// dlc is the state of one data link connection.
type dlc struct {
	id     DLC
	state  int
	vs, vr uint8
	queue  [][]byte // the messages that wait for the current UI(C)
	cur    []byte   // the unacknowledged UI(C); nil for none
	reset  bool     // a SABMR waits for its UA
	count  int      // the retransmissions of the current command
	start  time.Time
	last   time.Time // the last transmission
	failed bool      // the retransmission limits passed
}

// pending tells whether a command waits for its acknowledgement.
func (d *dlc) pending() bool { return d.reset || d.cur != nil }

// sendReq is a message from layer 3.
type sendReq struct {
	dlc DLC
	msg []byte
}

// Link is the data link of one D channel. One goroutine (Run) runs all
// the DLCs: it reads the frames, sends the messages and retransmits the
// commands.
type Link struct {
	t    Transport
	cfg  LinkConfig
	dlcs map[DLC]*dlc
	in   chan Indication
	out  chan sendReq
	done chan struct{}
}

// ErrClosed tells that the link is closed.
var ErrClosed = errors.New("dpnss: link closed")

// NewLink makes a data link on a transport. Call Run to start it.
func NewLink(t Transport, cfg LinkConfig) *Link {
	cfg.setDefaults()
	l := &Link{t: t, cfg: cfg, dlcs: make(map[DLC]*dlc), in: make(chan Indication, 256),
		out: make(chan sendReq, 64), done: make(chan struct{})}
	for _, ch := range cfg.Channels {
		for _, v := range []bool{false, true} {
			id := DLC{Channel: ch, Virtual: v}
			l.dlcs[id] = &dlc{id: id}
		}
	}
	return l
}

// Indications returns the messages and events of the DLCs, in order.
func (l *Link) Indications() <-chan Indication { return l.in }

// Done is closed when Run ends.
func (l *Link) Done() <-chan struct{} { return l.done }

// Send queues a layer 3 message on a DLC. The DLC sends it after the
// messages before it have their acknowledgements.
//
//   - d: the DLC.
//   - msg: the message, 45 octets or fewer.
func (l *Link) Send(d DLC, msg []byte) error {
	if l.dlcs[d] == nil {
		return fmt.Errorf("dpnss: no DLC %v", d)
	}
	if len(msg) > maxInfo {
		return fmt.Errorf("dpnss: message of %d octets", len(msg))
	}
	select {
	case l.out <- sendReq{d, append([]byte(nil), msg...)}:
		return nil
	case <-l.done:
		return ErrClosed
	}
}

// Run resets all the DLCs at the same time (start-up method 1) and runs
// the link until ctx ends or the transport fails. It closes the
// transport.
func (l *Link) Run(ctx context.Context) error {
	defer close(l.done)
	defer l.t.Close()
	frames := make(chan frame, 64)
	errc := make(chan error, 1)
	go l.read(frames, errc)
	now := time.Now()
	for _, d := range l.dlcs {
		l.startReset(d, now)
	}
	tick := time.NewTicker(l.cfg.Repeat / 2)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errc:
			return err
		case f := <-frames:
			l.receive(f)
		case r := <-l.out:
			d := l.dlcs[r.dlc]
			d.queue = append(d.queue, r.msg)
			l.next(d)
		case now := <-tick.C:
			l.retransmit(now)
		}
	}
}

// read passes the valid frames of the transport to Run.
func (l *Link) read(frames chan<- frame, errc chan<- error) {
	buf := make([]byte, 512)
	for {
		n, err := l.t.ReadFrame(buf)
		if err != nil {
			errc <- err
			return
		}
		f, err := parseFrame(buf[:n], l.cfg.A)
		if err != nil || l.dlcs[f.dlc] == nil {
			continue // ND1301 section 3, 4.4.3: ignore
		}
		f.info = append([]byte(nil), f.info...)
		select {
		case frames <- f:
		case <-l.done:
			return
		}
	}
}

// write sends one frame.
func (l *Link) write(f frame) {
	if err := l.t.WriteFrame(appendFrame(nil, f, l.cfg.A)); err != nil {
		l.cfg.Log.Debug("dpnss: write", "err", err)
	}
}

// indicate gives an indication to layer 3. If layer 3 is too slow, the
// indication is lost, as a frame that the far end must send again.
func (l *Link) indicate(ind Indication) {
	select {
	case l.in <- ind:
	default:
		l.cfg.Log.Warn("dpnss: layer 3 is too slow", "dlc", ind.DLC)
	}
}

// startReset discards the current command and sends a SABMR (ND1301
// section 3, 4.4.5.1).
func (l *Link) startReset(d *dlc, now time.Time) {
	d.state, d.cur, d.reset, d.failed = stateResetAttempted, nil, true, false
	d.count, d.start, d.last = 0, now, now
	l.write(frame{typ: frameSABMR, dlc: d.id})
}

// next sends the first queued message, if the DLC can send one.
func (l *Link) next(d *dlc) {
	if d.cur != nil || d.reset || len(d.queue) == 0 {
		return
	}
	d.cur, d.queue = d.queue[0], d.queue[1:]
	d.state = stateInfoTransfer
	now := time.Now()
	d.count, d.start, d.last, d.failed = 0, now, now, false
	l.write(frame{typ: frameUIC, dlc: d.id, n: d.vs, info: d.cur})
}

// receive processes one frame of the far end.
func (l *Link) receive(f frame) {
	d := l.dlcs[f.dlc]
	switch f.typ {
	case frameSABMR:
		// A SABMR during a local reset is the acknowledgement
		// (ND1301 section 3, 4.4.5.3).
		inUse := d.state == stateInfoTransfer
		d.state, d.vs, d.vr, d.cur, d.reset, d.failed = stateResetComplete, 0, 0, nil, false, false
		l.write(frame{typ: frameUA, dlc: d.id})
		if inUse {
			l.indicate(Indication{Kind: Reset, DLC: d.id})
		}
		l.next(d)
	case frameUA:
		if d.reset {
			d.state, d.vs, d.vr, d.reset, d.failed = stateResetComplete, 0, 0, false, false
			l.next(d)
		}
	case frameUIC:
		if d.state != stateResetComplete && d.state != stateInfoTransfer {
			return
		}
		if f.n != d.vr {
			// A retransmission: acknowledge it again, but only in
			// the information transfer state (4.4.6.2).
			if d.state == stateInfoTransfer {
				l.write(frame{typ: frameUIR, dlc: d.id, n: f.n})
			}
			return
		}
		d.vr ^= 1
		d.state = stateInfoTransfer
		l.write(frame{typ: frameUIR, dlc: d.id, n: f.n})
		if len(f.info) > 0 { // an empty UI(C) is a test frame
			l.indicate(Indication{Kind: Message, DLC: d.id, Msg: f.info})
		}
	case frameUIR:
		if d.state == stateInfoTransfer && d.cur != nil && f.n == d.vs {
			d.vs ^= 1
			d.cur = nil
			l.next(d)
		}
	}
}

// retransmit sends again the commands that have no acknowledgement. A
// command fails when both NL and NT1 have passed (ND1301 section 3,
// 4.2.2). A UI(C) that fails resets the DLC. A SABMR that fails
// continues, more slowly.
func (l *Link) retransmit(now time.Time) {
	for _, d := range l.dlcs {
		if !d.pending() {
			continue
		}
		wait := l.cfg.Repeat
		if d.failed {
			wait = slowRepeat
		}
		if now.Sub(d.last) < wait {
			continue
		}
		if !d.failed && d.count >= l.cfg.NL && now.Sub(d.start) >= l.cfg.NT1 {
			if d.reset {
				l.cfg.Log.Warn("dpnss: no answer to reset", "dlc", d.id)
				d.failed = true
				continue
			}
			l.cfg.Log.Warn("dpnss: no acknowledgement", "dlc", d.id)
			l.indicate(Indication{Kind: Failure, DLC: d.id})
			l.startReset(d, now)
			continue
		}
		d.count++
		d.last = now
		if d.reset {
			l.write(frame{typ: frameSABMR, dlc: d.id})
		} else {
			l.write(frame{typ: frameUIC, dlc: d.id, n: d.vs, info: d.cur})
		}
	}
}

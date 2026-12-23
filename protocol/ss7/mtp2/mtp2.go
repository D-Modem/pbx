// Package mtp2 is the SS7 signalling link of an E1 or T1 timeslot
// (ITU-T Q.703, MTP level 2): signal units, alignment and proving, and
// the basic error correction with retransmission.
//
// Use it on a DAHDI channel with the mtp2 signalling: the driver
// repeats the last signal unit and drops the repeated ones that it
// receives.
package mtp2

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
	"github.com/D-Modem/pbx/protocol/ss7/mtp3"
)

// Transport carries the signal units of a timeslot, one unit for each
// read and write, without the flags and the FCS.
type Transport interface {
	ReadFrame(buf []byte) (int, error)
	WriteFrame(b []byte) error
	Close() error
}

// Status is the status of a link status signal unit (Q.703 11.1.2).
type Status uint8

// The link statuses.
const (
	SIO  Status = 0 // out of alignment
	SIN  Status = 1 // normal alignment
	SIE  Status = 2 // emergency alignment
	SIOS Status = 3 // out of service
	SIPO Status = 4 // processor outage
	SIB  Status = 5 // busy
)

// Unit is one signal unit.
type Unit struct {
	BSN, FSN uint8 // the backward and forward sequence numbers
	BIB, FIB bool  // the backward and forward indicator bits
	LSSU     bool  // a link status signal unit
	Status   Status
	MSU      []byte // the service information octet and the field; nil for a FISU or an LSSU
}

// ErrFormat tells that a signal unit is not valid.
var ErrFormat = errors.New("mtp2: bad signal unit")

// bit returns 0x80 when b is true.
func bit(b bool) byte {
	if b {
		return 0x80
	}
	return 0
}

// Append adds the encoded signal unit to b.
func (u Unit) Append(b []byte) []byte {
	b = append(b, u.BSN&0x7f|bit(u.BIB), u.FSN&0x7f|bit(u.FIB))
	switch {
	case u.LSSU:
		return append(b, 1, byte(u.Status))
	case u.MSU != nil:
		li := len(u.MSU)
		if li > 63 {
			li = 63
		}
		return append(append(b, byte(li)), u.MSU...)
	}
	return append(b, 0)
}

// Decode reads a signal unit. u.MSU points into b.
func Decode(b []byte) (Unit, error) {
	if len(b) < 3 {
		return Unit{}, ErrFormat
	}
	u := Unit{BSN: b[0] & 0x7f, BIB: b[0]&0x80 != 0, FSN: b[1] & 0x7f, FIB: b[1]&0x80 != 0}
	li := int(b[2] & 0x3f)
	body := b[3:]
	switch {
	case li == 0:
		if len(body) != 0 {
			return u, ErrFormat
		}
	case li <= 2:
		if len(body) < 1 {
			return u, ErrFormat
		}
		u.LSSU, u.Status = true, Status(body[0]&7)
	default:
		if len(body) < 2 || (li < 63 && len(body) != li) {
			return u, ErrFormat
		}
		u.MSU = body
	}
	return u, nil
}

// Config is the configuration of a link.
type Config struct {
	Format mtp3.Format // the point code format of the routing labels
	// Proving is the proving period; default 8.2 s (Q.703 T4 normal
	// at 64 kbit/s).
	Proving time.Duration
	// Align is the longest time to bring the link into service;
	// default 60 s.
	Align time.Duration
	// Ack is the longest wait for the acknowledgement of a message
	// (T7); default 2 s.
	Ack time.Duration
	Log *slog.Logger
}

// The errors of a link.
var (
	ErrAlignTimer = errors.New("mtp2: alignment timed out")
	ErrFailed     = errors.New("mtp2: link failure")
	ErrNotReady   = errors.New("mtp2: link not in service")
)

// state is the state of the link.
type state uint8

const (
	notAligned state = iota
	aligned          // SIN sent, proving
	ready            // proving done, FISU sent
	inService
)

// Link is one MTP2 signalling link (mtp3.Link).
type Link struct {
	t    Transport
	cfg  Config
	data func(d m3ua.ProtocolData)

	out  chan []byte // the MTP3 messages to send
	up   chan struct{}
	done chan struct{}

	mu   sync.Mutex
	inS  bool
	err  error
	once sync.Once
}

// Start aligns the link and returns when it is in service. Each
// received message goes to data, which must not keep d.Data.
func Start(ctx context.Context, t Transport, cfg Config, data func(d m3ua.ProtocolData)) (*Link, error) {
	if cfg.Proving == 0 {
		cfg.Proving = 8200 * time.Millisecond
	}
	if cfg.Align == 0 {
		cfg.Align = time.Minute
	}
	if cfg.Ack == 0 {
		cfg.Ack = 2 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	l := &Link{t: t, cfg: cfg, data: data, out: make(chan []byte, 256), up: make(chan struct{}), done: make(chan struct{})}
	go l.run(ctx)
	select {
	case <-l.up:
		return l, nil
	case <-l.done:
		return nil, l.Err()
	}
}

// sent is a message that waits for its acknowledgement.
type sent struct {
	fsn   uint8
	msu   []byte
	at    time.Time
	again bool // sent again after a quarter of T7
}

// run runs the link until it fails or ctx ends.
func (l *Link) run(ctx context.Context) {
	frames := make(chan []byte, 64)
	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 512)
		for {
			n, err := l.t.ReadFrame(buf)
			if err != nil {
				readErr <- err
				return
			}
			frames <- append([]byte(nil), buf[:n]...)
		}
	}()
	var (
		st               = notAligned
		fsn, bsn  uint8  = 127, 127 // the last FSN sent and the last FSN accepted
		fib, bib         = true, true
		rtb       []sent // the retransmission buffer
		peerReady bool
		proving   <-chan time.Time
		alignEnd  = time.After(l.cfg.Align)
		tick      = time.NewTicker(200 * time.Millisecond)
	)
	defer tick.Stop()
	defer l.t.Close()
	write := func(u Unit) {
		u.BSN, u.BIB = bsn, bib
		if u.MSU == nil {
			u.FSN, u.FIB = fsn, fib
		}
		if err := l.t.WriteFrame(u.Append(nil)); err != nil {
			l.cfg.Log.Debug("mtp2: write", "err", err)
		}
	}
	status := func() {
		switch st {
		case notAligned:
			write(Unit{LSSU: true, Status: SIO})
		case aligned:
			write(Unit{LSSU: true, Status: SIN})
		default:
			write(Unit{})
		}
	}
	fail := func(err error) {
		write(Unit{LSSU: true, Status: SIOS})
		l.stop(err)
	}
	status()
	for {
		select {
		case <-ctx.Done():
			fail(ctx.Err())
			return
		case <-l.done:
			write(Unit{LSSU: true, Status: SIOS})
			return
		case err := <-readErr:
			l.stop(err)
			return
		case <-alignEnd:
			if st != inService {
				fail(ErrAlignTimer)
				return
			}
		case <-proving:
			proving = nil
			st = ready
			status()
			if peerReady {
				st = inService
				l.setUp()
			}
		case <-tick.C:
			if len(rtb) > 0 && time.Since(rtb[0].at) > l.cfg.Ack {
				l.cfg.Log.Warn("mtp2: no acknowledgement")
				fail(ErrFailed)
				return
			}
			if len(rtb) > 0 && !rtb[0].again && time.Since(rtb[0].at) > l.cfg.Ack/4 {
				// The last messages can be lost with no later message
				// to show the gap: send them again once.
				for i := range rtb {
					rtb[i].again = true
					write(Unit{FSN: rtb[i].fsn, FIB: fib, MSU: rtb[i].msu})
				}
			}
			status()
		case msu := <-l.outIf(st == inService):
			fsn = (fsn + 1) & 0x7f
			rtb = append(rtb, sent{fsn: fsn, msu: msu, at: time.Now()})
			write(Unit{FSN: fsn, FIB: fib, MSU: msu})
		case b := <-frames:
			u, err := Decode(b)
			if err != nil {
				continue
			}
			if u.LSSU {
				switch {
				case st == inService || (st == ready && u.Status != SIN && u.Status != SIE):
					if st == inService {
						l.cfg.Log.Warn("mtp2: the far end left service", "status", u.Status)
						fail(ErrFailed)
						return
					}
					if u.Status == SIOS {
						st, proving, peerReady = notAligned, nil, false
						status()
					}
				case u.Status == SIOS:
					st, proving = notAligned, nil
					status()
				case st == notAligned && (u.Status == SIO || u.Status == SIN || u.Status == SIE):
					st = aligned
					status()
					proving = time.After(l.cfg.Proving)
				case st == aligned && u.Status == SIO:
					// The far end starts again: prove again.
					status()
					proving = time.After(l.cfg.Proving)
				}
				continue
			}
			// A FISU or an MSU: the far end has finished proving.
			if st == ready {
				st = inService
				l.setUp()
			} else if st != inService {
				peerReady = true
				continue
			}
			// The acknowledgements: drop the messages to BSN.
			for len(rtb) > 0 && (u.BSN-rtb[0].fsn)&0x7f < 64 {
				rtb = rtb[1:]
			}
			if u.BIB != fib {
				// Negative acknowledgement: send the rest again.
				fib = !fib
				for i := range rtb {
					rtb[i].at = time.Now()
					write(Unit{FSN: rtb[i].fsn, FIB: fib, MSU: rtb[i].msu})
				}
			}
			if u.MSU == nil {
				continue
			}
			switch {
			case u.FSN == (bsn+1)&0x7f && u.FIB == bib:
				bsn = u.FSN
				if d, err := l.cfg.Format.ParseMSU(u.MSU); err == nil {
					l.data(d)
				}
				write(Unit{})
			case (bsn-u.FSN)&0x7f < 64:
				// A message again: drop it.
			case u.FIB == bib:
				// A message is missing: ask for it once.
				bib = !bib
				write(Unit{})
			}
		}
	}
}

// outIf returns the queue of messages when on, or nil.
func (l *Link) outIf(on bool) chan []byte {
	if on {
		return l.out
	}
	return nil
}

// setUp records that the link is in service.
func (l *Link) setUp() {
	l.mu.Lock()
	l.inS = true
	l.mu.Unlock()
	close(l.up)
	l.cfg.Log.Info("mtp2: link in service")
}

// stop ends the link.
func (l *Link) stop(err error) {
	l.once.Do(func() {
		l.mu.Lock()
		l.inS, l.err = false, err
		l.mu.Unlock()
		close(l.done)
	})
}

// Send queues an MTP3 message.
func (l *Link) Send(d m3ua.ProtocolData) error {
	if l.State() != m3ua.StateActive {
		return ErrNotReady
	}
	select {
	case l.out <- l.cfg.Format.AppendMSU(nil, d):
		return nil
	case <-l.done:
		return ErrNotReady
	}
}

// State returns StateActive when the link is in service.
func (l *Link) State() m3ua.State {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inS {
		return m3ua.StateActive
	}
	return m3ua.StateDown
}

// Done is closed when the link ends.
func (l *Link) Done() <-chan struct{} { return l.done }

// Err returns why the link ended.
func (l *Link) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// Close takes the link out of service.
func (l *Link) Close() error {
	l.stop(ErrFailed)
	return nil
}

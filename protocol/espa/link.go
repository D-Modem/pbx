package espa

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"
)

// Config is the part of a station on the link.
type Config struct {
	Address byte // the address of this station, '0' to '9'; default '2' (the paging system)
	Peer    byte // the address of the other station; default '1' (the telephone system)
	// Control makes this station the control station: it polls the
	// peer, and it polls itself to send its blocks. Without Control,
	// this station sends its blocks only when the peer polls it.
	Control bool
	Poll    time.Duration // Control: the time between two polls; default 1 s
	Answer  time.Duration // the time to wait for ACK or NAK; default 3 s
	Idle    time.Duration // the end of a transaction with no characters; default 10 s
	// Handle gets each good block that the peer sends to this station,
	// and returns 0 for ACK or an error code for NAK (ErrBusy,
	// ErrInvalid). It must return quickly.
	Handle func(Block) byte
	Log    *slog.Logger // nil: no log
}

// Errors of Send.
var (
	ErrQueue   = errors.New("espa: the queue of blocks is full")
	ErrRefused = errors.New("espa: the peer refused the block")
	ErrNoReply = errors.New("espa: the peer did not answer")
)

// queueLen is the number of blocks that can wait for a poll.
const queueLen = 64

// Link is one station on an ESPA 4.4.4 link. It keeps the blocks to
// send while the connection is down.
type Link struct {
	cfg  Config
	jobs chan *job
}

// job is one block to send and the result of the send.
type job struct {
	ctx  context.Context
	b    Block
	done chan error // gets one result
}

// New makes a station and sets the defaults of cfg.
func New(cfg Config) *Link {
	cfg.Address = cmp.Or(cfg.Address, '2')
	cfg.Peer = cmp.Or(cfg.Peer, '1')
	cfg.Poll = cmp.Or(cfg.Poll, time.Second)
	cfg.Answer = cmp.Or(cfg.Answer, 3*time.Second)
	cfg.Idle = cmp.Or(cfg.Idle, 10*time.Second)
	if cfg.Handle == nil {
		cfg.Handle = func(Block) byte { return 0 }
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Link{cfg: cfg, jobs: make(chan *job, queueLen)}
}

// Send sends a block to the peer and returns when the peer accepts it
// (ACK). Without Control, the block waits for the next poll.
func (l *Link) Send(ctx context.Context, b Block) error {
	j := &job{ctx: ctx, b: b, done: make(chan error, 1)}
	select {
	case l.jobs <- j:
	default:
		return ErrQueue
	}
	select {
	case err := <-j.done:
		return err
	case <-ctx.Done():
		return ctx.Err() // the station drops the block
	}
}

// Run runs the station on a connection until the connection fails or
// ctx ends. It closes rw.
//
//   - rw: a serial port or a TCP connection to a serial server.
func (l *Link) Run(ctx context.Context, rw io.ReadWriteCloser) error {
	stop := context.AfterFunc(ctx, func() { rw.Close() })
	defer stop()
	defer rw.Close()
	s := &session{Link: l, w: rw, toks: make(chan token, 16), afterEOT: true}
	go s.read(rw)
	err := s.run(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// The kinds of token. A block token has the kind SOH.
type token struct {
	kind   byte   // SOH, EOT, ENQ, ACK or NAK
	prefix byte   // ENQ: the address; NAK: the error code; 0 if none
	block  []byte // SOH: the characters between SOH and ETX
	bad    bool   // SOH: the BCC is wrong or the block is too long
}

// session is the state of a station on one connection.
type session struct {
	*Link
	w       io.Writer
	toks    chan token // closed when the connection fails
	readErr error      // the error of the connection, after toks closes
	queue   []*job     // the blocks that wait for a poll
	// afterEOT tells that the line is free: the next "<address> ENQ"
	// is a poll. In a transaction it is a select.
	afterEOT bool
	slave    bool // the peer selected this station
}

// read cuts the characters of the connection into tokens until the
// connection fails.
func (s *session) read(r io.Reader) {
	defer close(s.toks)
	br := bufio.NewReader(r)
	var (
		prefix  byte
		inBlock bool
		afterET bool // the next character is the BCC
		buf     []byte
	)
	for {
		c, err := br.ReadByte()
		if err != nil {
			s.readErr = err
			return
		}
		c &= 0x7f // the parity bit, if the port keeps it
		if inBlock {
			switch {
			case afterET:
				bad := BCC(append(buf, ETX)) != c
				s.toks <- token{kind: SOH, block: buf, bad: bad}
				inBlock, afterET, buf = false, false, nil
			case c == ETX:
				afterET = true
			case c == SOH:
				buf = buf[:0] // a new block: the sender started again
			case len(buf) >= maxBlock:
				s.toks <- token{kind: SOH, bad: true}
				inBlock, buf = false, nil
			default:
				buf = append(buf, c)
			}
			continue
		}
		switch c {
		case SOH:
			inBlock, buf = true, make([]byte, 0, 64)
		case ENQ, NAK, ACK, EOT:
			s.toks <- token{kind: c, prefix: prefix}
		default:
			if c >= 0x20 && c < 0x7f {
				prefix = c
				continue
			}
		}
		prefix = 0
	}
}

// run handles the tokens, the polls and the blocks to send.
func (s *session) run(ctx context.Context) error {
	idle := time.NewTimer(s.cfg.Idle)
	defer idle.Stop()
	var poll <-chan time.Time
	if s.cfg.Control {
		t := time.NewTicker(s.cfg.Poll)
		defer t.Stop()
		poll = t.C
	}
	for {
		var err error
		select {
		case <-ctx.Done():
			return ctx.Err()
		case j := <-s.jobs:
			s.queue = append(s.queue, j)
			if s.cfg.Control && s.afterEOT {
				err = s.transmit(true)
			}
		case t, ok := <-s.toks:
			if !ok {
				return cmp.Or(s.readErr, io.EOF)
			}
			idle.Reset(s.cfg.Idle)
			err = s.handle(t)
		case <-poll:
			if !s.afterEOT {
				break
			}
			if s.take(); len(s.queue) > 0 {
				err = s.transmit(true)
			} else {
				err = s.write(s.cfg.Peer, ENQ)
				s.afterEOT = false
				idle.Reset(s.cfg.Answer)
			}
		case <-idle.C:
			// No characters: the transaction is over. The control
			// station takes the line back with EOT.
			if !s.afterEOT && s.cfg.Control {
				err = s.write(EOT)
			}
			s.afterEOT, s.slave = true, false
			idle.Reset(s.cfg.Idle)
		}
		if err != nil {
			return err
		}
	}
}

// handle handles one token outside a transmission of this station.
func (s *session) handle(t token) error {
	me := s.cfg.Address
	switch t.kind {
	case EOT:
		s.afterEOT, s.slave = true, false
	case ENQ:
		switch {
		case t.prefix == me && s.afterEOT && !s.cfg.Control:
			// The peer polls this station.
			if s.take(); len(s.queue) > 0 {
				return s.transmit(false)
			}
			return s.write(EOT)
		case t.prefix == me && !s.afterEOT:
			// The polled station selects this station.
			s.slave = true
			return s.write(ACK)
		default:
			s.afterEOT = false // a poll or a select of another station
		}
	case SOH:
		if !s.slave {
			return nil
		}
		if t.bad {
			return s.write(ErrTransmission, NAK)
		}
		b, err := Parse(t.block)
		if err != nil {
			s.cfg.Log.Info("espa: bad block", "err", err)
			return s.write(ErrInvalid, NAK)
		}
		if code := s.cfg.Handle(b); code != 0 {
			return s.write(code, NAK)
		}
		return s.write(ACK)
	}
	return nil
}

// take moves the blocks that wait in the channel to the queue.
func (s *session) take() {
	for {
		select {
		case j := <-s.jobs:
			s.queue = append(s.queue, j)
		default:
			return
		}
	}
}

// transmit selects the peer, sends the blocks of the queue, and ends
// the transaction with EOT.
//
//   - self: the control station polls itself first.
func (s *session) transmit(self bool) error {
	if self {
		if err := s.write(s.cfg.Address, ENQ); err != nil {
			return err
		}
	}
	defer func() { s.afterEOT, s.slave = true, false }()
	if err := s.write(s.cfg.Peer, ENQ); err != nil {
		return err
	}
	t, err := s.await()
	switch {
	case err != nil && !errors.Is(err, ErrNoReply):
		return err
	case err != nil || t.kind != ACK:
		// The peer is busy or not there. The blocks wait for the next
		// poll.
		s.cfg.Log.Info("espa: the peer did not take the select", "err", err, "reply", t.kind)
		return s.write(EOT)
	}
	for len(s.queue) > 0 {
		j := s.queue[0]
		s.queue = s.queue[1:]
		if j.ctx.Err() != nil {
			continue // the sender stopped waiting
		}
		err := s.sendBlock(j.b)
		j.done <- err
		if errors.Is(err, ErrNoReply) {
			break // the peer is gone: the line is free again with EOT
		}
		if err != nil && !errors.Is(err, ErrRefused) {
			return err
		}
	}
	return s.write(EOT)
}

// sendBlock sends one block. After NAK for a transmission error it
// sends the block one more time.
func (s *session) sendBlock(b Block) error {
	p := b.Encode()
	for range 2 {
		if _, err := s.w.Write(p); err != nil {
			return err
		}
		t, err := s.await()
		switch {
		case err != nil:
			return err
		case t.kind == ACK:
			return nil
		case t.kind == NAK && t.prefix == ErrTransmission:
			continue
		case t.kind == EOT:
			return fmt.Errorf("%w: EOT", ErrRefused)
		default:
			return fmt.Errorf("%w: error %q", ErrRefused, t.prefix)
		}
	}
	return fmt.Errorf("%w: transmission error two times", ErrRefused)
}

// await waits for ACK, NAK or EOT from the peer.
func (s *session) await() (token, error) {
	timer := time.NewTimer(s.cfg.Answer)
	defer timer.Stop()
	for {
		select {
		case t, ok := <-s.toks:
			if !ok {
				return token{}, cmp.Or(s.readErr, io.EOF)
			}
			if t.kind == ACK || t.kind == NAK || t.kind == EOT {
				return t, nil
			}
		case <-timer.C:
			return token{}, ErrNoReply
		}
	}
}

// write sends control characters.
func (s *session) write(p ...byte) error {
	_, err := s.w.Write(p)
	return err
}

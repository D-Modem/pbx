package iax

import (
	"net/netip"
	"sync"
	"time"

	"github.com/D-Modem/pbx/protocol/iax"
)

// The retransmission of full frames (RFC 5456 section 7).
const (
	firstRetry = 500 * time.Millisecond // the first wait for an ACK; it doubles after each retry
	maxTries   = 6                      // the sends of one frame before the call fails
	inDepth    = 32                     // the frames that wait for the logic of a call
)

// pending is a full frame that waits for its ACK.
type pending struct {
	oseq  uint8
	pkt   []byte
	tries int
	next  time.Time
	wait  time.Duration
}

// pcall is one IAX2 call: a local call number with its far end. A
// call, a leg, a registration and a POKE each use one. It sends full
// frames again until the far end acknowledges them, and it gives the
// frames that it receives, in order, to the logic of the call (in).
type pcall struct {
	ch    *Channel
	local uint16         // the local call number
	addr  netip.AddrPort // the far end
	start time.Time      // the time 0 of the timestamps

	mu      sync.Mutex
	remote  uint16 // the call number of the far end; 0 before its first frame
	oseq    uint8  // the sequence number of the next counted frame
	iseq    uint8  // the sequence number of the next frame that we expect
	queue   []*pending
	lastTS  uint32 // the last timestamp that we sent
	voiceTS uint32 // the timestamp of the last full voice frame that we received
	ep      *endpoint
	closed  bool

	in   chan iax.Full // the frames for the logic of the call
	done chan struct{} // closed when the call ends
	err  error         // why the call ended; set before done closes
}

// ts returns the timestamp of a new frame: milliseconds since the
// start, always more than the last one. p.mu is held.
func (p *pcall) ts() uint32 {
	t := uint32(time.Since(p.start).Milliseconds())
	if t <= p.lastTS {
		t = p.lastTS + 1
	}
	p.lastTS = t
	return t
}

// send sends a full frame and keeps it until the far end acknowledges
// it.
//
//   - typ, sub: the frame type and subclass.
//   - data: the payload, for example information elements.
func (p *pcall) send(typ uint8, sub uint64, data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sendLocked(typ, sub, data, p.ts())
}

// sendIEs sends an IAX frame with information elements.
func (p *pcall) sendIEs(sub uint64, ies iax.IEs) { p.send(iax.TypeIAX, sub, ies.Append(nil)) }

// sendLocked sends a full frame. p.mu is held.
//
//   - ts: the timestamp of the frame.
func (p *pcall) sendLocked(typ uint8, sub uint64, data []byte, ts uint32) {
	if p.closed {
		return
	}
	f := iax.Full{Src: p.local, Dst: p.remote, TS: ts, OSeq: p.oseq, ISeq: p.iseq, Type: typ, Sub: sub, Data: data}
	pkt := f.Append(make([]byte, 0, 12+len(data)))
	if f.Counts() {
		p.oseq++
	}
	if f.NeedsAck() {
		p.queue = append(p.queue, &pending{oseq: f.OSeq, pkt: pkt, tries: 1, wait: firstRetry, next: time.Now().Add(firstRetry)})
	}
	p.ch.write(pkt, p.addr)
}

// ack sends an ACK for a frame. p.mu is held.
func (p *pcall) ack(f iax.Full) {
	a := iax.Full{Src: p.local, Dst: f.Src, TS: f.TS, OSeq: p.oseq, ISeq: p.iseq, Type: iax.TypeIAX, Sub: iax.CmdAck}
	p.ch.write(a.Append(make([]byte, 0, 12)), p.addr)
}

// acked removes the frames that the far end has: the frames before
// iseq. p.mu is held.
func (p *pcall) acked(iseq uint8) {
	q := p.queue[:0]
	for _, e := range p.queue {
		if int8(e.oseq-iseq) >= 0 {
			q = append(q, e)
		}
	}
	p.queue = q
}

// receive handles a full frame of the call. The read loop calls it.
func (p *pcall) receive(f iax.Full) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if p.remote == 0 && f.Src != 0 {
		p.remote = f.Src
		p.ch.bindRemote(p)
	}
	if f.Type == iax.TypeIAX && f.Sub == iax.CmdCallToken {
		p.deliver(f) // sent outside the sequence numbers
		return
	}
	p.acked(f.ISeq)
	if f.Type == iax.TypeIAX {
		switch f.Sub {
		case iax.CmdAck:
			return
		case iax.CmdVNAK:
			p.resendAll()
			return
		case iax.CmdInval:
			p.endLocked(errInval)
			return
		}
	}
	switch d := int8(f.OSeq - p.iseq); {
	case d < 0:
		p.ack(f) // a retransmission: the ACK was lost
		return
	case d > 0:
		// A frame is missing: ask for the frames again.
		v := iax.Full{Src: p.local, Dst: f.Src, TS: f.TS, OSeq: p.oseq, ISeq: p.iseq, Type: iax.TypeIAX, Sub: iax.CmdVNAK}
		p.ch.write(v.Append(nil), p.addr)
		return
	}
	p.iseq++
	p.ack(f)
	p.deliver(f)
}

// deliver gives an in-order frame to the media or to the logic. p.mu
// is held.
func (p *pcall) deliver(f iax.Full) {
	switch f.Type {
	case iax.TypeVoice:
		p.voiceTS = f.TS
		if p.ep != nil {
			p.ep.voice(f.Data, f.TS)
		}
		return
	case iax.TypeDTMFEnd:
		if p.ep != nil {
			p.ep.digit(byte(f.Sub))
		}
		return
	case iax.TypeDTMFBgn, iax.TypeCNG, iax.TypeNull, iax.TypeText, iax.TypeImage, iax.TypeHTML, iax.TypeVideo:
		return
	case iax.TypeIAX:
		switch f.Sub {
		case iax.CmdPing, iax.CmdPoke:
			p.sendLocked(iax.TypeIAX, iax.CmdPong, nil, f.TS)
			return
		case iax.CmdLagRq:
			p.sendLocked(iax.TypeIAX, iax.CmdLagRp, nil, f.TS)
			return
		case iax.CmdPong, iax.CmdLagRp:
			return
		}
	}
	f.Data = append([]byte(nil), f.Data...) // the read buffer is used again
	select {
	case p.in <- f:
	default:
		p.ch.log.Warn("iax: frame dropped: the call does not read", "call", p.local, "frame", f.String())
	}
}

// mini handles a mini frame of the call.
func (p *pcall) mini(m iax.Mini) {
	p.mu.Lock()
	ep, base := p.ep, p.voiceTS
	p.mu.Unlock()
	if ep == nil {
		return
	}
	ts := base&0xffff0000 | uint32(m.TS)
	if ts < base {
		ts += 0x10000 // the low 16 bits went past 0xffff
	}
	ep.voice(m.Data, ts)
}

// resendAll sends all frames that wait for an ACK again. p.mu is held.
func (p *pcall) resendAll() {
	for _, e := range p.queue {
		p.ch.write(retransmission(e.pkt), p.addr)
	}
}

// retransmission sets the R bit of a full frame.
func retransmission(pkt []byte) []byte {
	pkt[2] |= 0x80
	return pkt
}

// retry sends the frames whose ACK is late again, and ends the call
// when one frame got no ACK after maxTries. The channel calls it often.
func (p *pcall) retry(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.queue {
		if now.Before(e.next) {
			continue
		}
		if e.tries >= maxTries {
			p.endLocked(errNoAnswer)
			return
		}
		e.tries++
		e.wait *= 2
		e.next = now.Add(e.wait)
		p.ch.write(retransmission(e.pkt), p.addr)
	}
}

// waitAcked waits until the far end acknowledged all frames, or for
// at most d.
func (p *pcall) waitAcked(d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		p.mu.Lock()
		n := len(p.queue)
		p.mu.Unlock()
		if n == 0 {
			return
		}
		select {
		case <-p.done:
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// restart sends the first frame of the call again from sequence
// number 0, for example a NEW with a call token.
func (p *pcall) restart(sub uint64, ies iax.IEs) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.remote != 0 {
		p.ch.unbindRemote(p)
	}
	p.queue, p.oseq, p.iseq, p.remote = nil, 0, 0, 0
	p.sendLocked(iax.TypeIAX, sub, ies.Append(nil), p.ts())
}

// end ends the call and frees its call number.
//
//   - err: why it ended; nil for a normal end.
func (p *pcall) end(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.endLocked(err)
}

// endLocked ends the call. p.mu is held.
func (p *pcall) endLocked(err error) {
	if p.closed {
		return
	}
	p.closed, p.err, p.queue = true, err, nil
	if p.ep != nil {
		p.ep.close()
	}
	close(p.done)
	p.ch.free(p)
}

// next waits for the next frame of the logic.
//
//   - d: the longest wait.
func (p *pcall) next(d time.Duration) (iax.Full, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case f := <-p.in:
		return f, nil
	case <-p.done:
		if p.err != nil {
			return iax.Full{}, p.err
		}
		return iax.Full{}, errEnded
	case <-t.C:
		return iax.Full{}, errTimeout
	}
}

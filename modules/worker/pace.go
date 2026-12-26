package worker

import (
	"context"
	"time"

	"github.com/D-Modem/pbx/media"
)

// The silence of each G.711 law: the code of the zero sample.
const (
	silenceU = 0xFF // mu-law
	silenceA = 0xD5 // A-law
)

// paceGap is how long the call can send no frame before the pacer
// starts to send silence. It is longer than the jitter of a usual
// network, so that the pacer does not add frames between two late
// packets.
const paceGap = 200 * time.Millisecond

// holder is an endpoint that knows if its far end holds the call, for
// example an rtp.Session.
type holder interface{ Held() bool }

// pacer reads the frames of a call for a worker, and fills the gaps
// with silence frames.
//
// The modem of a worker runs on the frames that it gets: one frame in,
// one frame out. With no frames, its time stops. A V.92 analogue modem
// on hold (modem-on-hold) sends nothing, because its ATA holds the
// call. The worker must then count the hold time, and it must hear
// silence, as a server modem on a telephone line does. Thus, while the
// far end holds the call, or after paceGap with no frame, the pacer
// sends one silence frame each packet time.
//
// A pacer is for one direction of one call, from one goroutine.
type pacer struct {
	ep     media.Endpoint
	held   func() bool // the hold state of ep; nil if ep has none
	silent byte        // the silence code of the law of ep
	ptime  time.Duration
	in     chan result
	timer  *time.Timer // the wait of ReadFrame; one timer for all reads

	last    time.Time // when the last frame was returned
	filling bool      // the last frame was silence
	seq     uint16    // of the last frame
	ts      uint32
	samples uint32 // in one frame

	// onHold is called when the hold state changes; nil for none.
	onHold func(on bool)
	isHeld bool // the hold state that onHold saw last
}

// result is one ReadFrame of the endpoint.
type result struct {
	f   *media.Frame
	err error
}

// newPacer returns a pacer for an endpoint, or nil when the endpoint
// does not carry G.711: the pacer cannot make silence for other codecs.
//
//   - ctx: the context of the call. It stops the read goroutine.
//   - ep: the audio of the call.
func newPacer(ctx context.Context, ep media.Endpoint) *pacer {
	format := ep.Format()
	var silent byte
	switch format.Codec {
	case media.CodecPCMU:
		silent = silenceU
	case media.CodecPCMA:
		silent = silenceA
	default:
		return nil
	}
	ptime := format.Ptime
	if ptime <= 0 {
		ptime = 20 * time.Millisecond
	}
	p := &pacer{ep: ep, silent: silent, ptime: ptime, samples: uint32(format.Samples()),
		in: make(chan result), last: time.Now()}
	if h, ok := ep.(holder); ok {
		p.held = h.Held
	}
	go p.read(ctx)
	return p
}

// read copies the frames of the endpoint to p.in until an error.
//
//   - ctx: stops the copy.
func (p *pacer) read(ctx context.Context) {
	for {
		f, err := p.ep.ReadFrame(ctx)
		select {
		case p.in <- result{f, err}:
		case <-ctx.Done():
			if f != nil {
				f.Release()
			}
			return
		}
		if err != nil {
			return
		}
	}
}

// heldNow tells if the far end holds the call, and calls onHold when
// that changes.
func (p *pacer) heldNow() bool {
	on := p.held != nil && p.held()
	if on != p.isHeld {
		p.isHeld = on
		if p.onHold != nil {
			p.onHold(on)
		}
	}
	return on
}

// ReadFrame returns the next frame of the call, or a silence frame when
// the call is on hold or sends no frames.
//
//   - ctx: ends the wait.
func (p *pacer) ReadFrame(ctx context.Context) (*media.Frame, error) {
	wait := paceGap
	if p.filling || p.heldNow() {
		wait = p.ptime
	}
	if p.timer == nil {
		p.timer = time.NewTimer(time.Until(p.last.Add(wait)))
	} else {
		p.timer.Reset(time.Until(p.last.Add(wait)))
	}
	defer p.timer.Stop()
	select {
	case r := <-p.in:
		if r.err != nil {
			return nil, r.err
		}
		p.last, p.filling = time.Now(), false
		p.heldNow()
		if !r.f.Event {
			p.seq, p.ts = r.f.Seq, r.f.Timestamp
		}
		return r.f, nil
	case <-p.timer.C:
		return p.silence(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// silence returns one silence frame that continues the numbers of the
// last frame.
func (p *pacer) silence() *media.Frame {
	f := media.NewFrame(p.ep.Format(), int(p.samples))
	for i := range f.Payload {
		f.Payload[i] = p.silent
	}
	p.seq++
	p.ts += p.samples
	f.Seq, f.Timestamp = p.seq, p.ts
	// The next frame is due one packet time after this one. After a
	// gap or a late wake-up, do not send a burst of frames to catch up.
	now := time.Now()
	if p.last = p.last.Add(p.ptime); p.last.Before(now.Add(-p.ptime)) {
		p.last = now
	}
	p.filling = true
	return f
}

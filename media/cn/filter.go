package cn

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
)

// Filter is a media.Endpoint that adds comfort noise to the frames that
// it reads from another endpoint. Its writes go to that endpoint
// unchanged.
//
// When no frame comes for the start delay, Filter sends a noise frame
// each packet time until audio comes again. A comfort noise frame (RFC
// 3389) from the endpoint changes into noise at its level at once. The
// first audio frame after noise has the marker bit, as for the start of
// a talkspurt (RFC 3551).
//
// Filter gives the frames its own sequence numbers and timestamps: the
// numbers continue across the noise, so that the far end sees no gap.
//
// A Filter is for one relay: call ReadFrame from one goroutine, with
// the same context each time.
type Filter struct {
	src   media.Endpoint
	gen   *Generator
	start time.Duration // the time with no frame before the first noise frame

	once sync.Once
	in   chan result

	// The state of ReadFrame.
	started    bool
	filling    bool
	last       time.Time // when the last frame was returned
	outSeq     uint16    // of the last frame out
	outTS      uint32
	inSeqBase  uint16 // the numbers of the first frame in, after the start or the last noise
	inTSBase   uint32
	outSeqBase uint16 // the numbers of that frame out
	outTSBase  uint32
}

// result is one ReadFrame of the source.
type result struct {
	f   *media.Frame
	err error
}

// minStart is the shortest start delay: shorter gaps are jitter, not
// silence.
const minStart = 60 * time.Millisecond

// NewFilter returns a filter that reads from src.
//
//   - src: the endpoint, in voice mode with a G.711 format. For another
//     codec, the filter only passes the frames through.
//   - level: the noise level in -dBov until the endpoint sends one;
//     DefaultLevel is usual.
func NewFilter(src media.Endpoint, level byte) *Filter {
	ptime := src.Format().Ptime
	if ptime <= 0 {
		ptime = 20 * time.Millisecond
	}
	return &Filter{src: src, gen: NewGenerator(level, rand.Uint64()), start: max(5*ptime, minStart)}
}

// Format returns the format of the source.
func (f *Filter) Format() media.Format { return f.src.Format() }

// WriteFrame writes to the source endpoint.
func (f *Filter) WriteFrame(ctx context.Context, fr *media.Frame) error {
	return f.src.WriteFrame(ctx, fr)
}

// ReadFrame returns the next frame of the source, or a noise frame when
// the source has no audio.
func (f *Filter) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f.once.Do(func() {
		f.in = make(chan result)
		go f.read(ctx)
	})
	format := f.src.Format()
	ptime := format.Ptime
	if ptime <= 0 {
		ptime = 20 * time.Millisecond
	}
	var timer <-chan time.Time
	if f.started {
		wait := f.start
		if f.filling {
			wait = ptime
		}
		t := time.NewTimer(time.Until(f.last.Add(wait)))
		defer t.Stop()
		timer = t.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-f.in:
			if r.err != nil {
				return nil, r.err
			}
			if r.f.CN {
				// RFC 3389: the first payload byte is the level. Send
				// noise at that level in place of the packet.
				if len(r.f.Payload) > 0 {
					f.gen.SetLevel(r.f.Payload[0])
				}
				r.f.Release()
				if !f.started {
					continue // no numbers yet
				}
				if n := f.noise(format); n != nil {
					return n, nil
				}
				continue
			}
			return f.pass(r.f), nil
		case <-timer:
			if n := f.noise(format); n != nil {
				return n, nil
			}
			timer = nil // not G.711: wait for the source only
		}
	}
}

// read copies the frames of the source to f.in until ctx ends or the
// source fails.
func (f *Filter) read(ctx context.Context) {
	for {
		fr, err := f.src.ReadFrame(ctx)
		select {
		case f.in <- result{fr, err}:
		case <-ctx.Done():
			if fr != nil {
				fr.Release()
			}
			return
		}
		if err != nil {
			return
		}
	}
}

// pass gives a frame of the source the numbers of the filter output.
func (f *Filter) pass(fr *media.Frame) *media.Frame {
	switch {
	case !f.started:
		f.started = true
		f.inSeqBase, f.inTSBase = fr.Seq, fr.Timestamp
		f.outSeqBase, f.outTSBase = fr.Seq, fr.Timestamp
	case f.filling:
		// Audio again after noise: continue from the last noise frame.
		f.filling = false
		f.inSeqBase, f.inTSBase = fr.Seq, fr.Timestamp
		f.outSeqBase = f.outSeq + 1
		f.outTSBase = f.outTS + uint32(fr.Format.Samples())
		if !fr.Event {
			fr.Marker = true
		}
	}
	fr.Seq = f.outSeqBase + (fr.Seq - f.inSeqBase)
	fr.Timestamp = f.outTSBase + (fr.Timestamp - f.inTSBase)
	f.outSeq, f.outTS = fr.Seq, fr.Timestamp
	f.last = time.Now()
	return fr
}

// noise returns the next noise frame, or nil if the format is not
// G.711.
func (f *Filter) noise(format media.Format) *media.Frame {
	n := format.Samples()
	if n <= 0 || n > media.MaxPayload {
		return nil
	}
	fr := media.NewFrame(format, n)
	if !f.gen.Fill(format.Codec, fr.Payload) {
		fr.Release()
		return nil
	}
	f.filling = true
	f.outSeq++
	f.outTS += uint32(n)
	fr.Seq, fr.Timestamp = f.outSeq, f.outTS
	f.last = time.Now()
	return fr
}

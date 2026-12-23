package cn

import (
	"context"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/tone"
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
// While the far end of the source holds the call (the source has a
// Held method that returns true), Filter sends music on hold in place
// of the frames of the source, if it has a music source.
//
// A Filter is for one relay: call ReadFrame from one goroutine, with
// the same context each time.
type Filter struct {
	src   media.Endpoint
	gen   *Generator
	music Source        // nil for no music on hold
	held  func() bool   // the hold state of src; nil if src has none
	start time.Duration // the time with no frame before the first noise frame

	// Modem detection (WatchModem): when a modem or fax tone comes, the
	// filter stops all noise and music.
	modem *tone.ModemDetector
	data  *atomic.Bool // true after a modem tone; shared by the filters of one bridge
	found func()       // called once, by the filter that heard the tone

	once sync.Once
	in   chan result

	// The state of ReadFrame.
	started    bool
	filling    bool
	musicOn    bool      // the last fill frame was music
	last       time.Time // when the last frame was returned
	outSeq     uint16    // of the last frame out
	outTS      uint32
	inSeqBase  uint16 // the numbers of the first frame in, after the start or the last noise
	inTSBase   uint32
	outSeqBase uint16 // the numbers of that frame out
	outTSBase  uint32
}

// Source makes G.711 audio to fill a frame: noise (Generator) or music
// on hold.
type Source interface {
	// Fill writes audio into p, encoded for codec, and returns false
	// if it cannot make that codec.
	Fill(codec media.Codec, p []byte) bool
}

// holder is an endpoint that knows if its far end holds the call, for
// example an rtp.Session.
type holder interface{ Held() bool }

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
	f := &Filter{src: src, gen: NewGenerator(level, rand.Uint64()), start: max(5*ptime, minStart)}
	if h, ok := src.(holder); ok {
		f.held = h.Held
	}
	return f
}

// SetMusic sets the music on hold of the filter. Call it before the
// first ReadFrame.
//
//   - m: the music; nil for none. The filter does not close it.
func (f *Filter) SetMusic(m Source) { f.music = m }

// WatchModem makes the filter listen for the answer or calling tone of
// a modem or a fax machine (tone.ModemDetector). After the tone, this
// filter and each filter with the same flag pass the frames of their
// source only: no noise, no music, and no noise for comfort noise
// packets. Noise and music stop a modem. Call it before the first
// ReadFrame.
//
//   - data: the flag of the bridge; WatchModem sets it.
//   - found: called once when this filter hears the tone first; nil
//     for none.
func (f *Filter) WatchModem(data *atomic.Bool, found func()) {
	f.modem, f.data, f.found = tone.NewModemDetector(), data, found
}

// isData tells if a modem tone came: the filter only passes frames.
func (f *Filter) isData() bool { return f.data != nil && f.data.Load() }

// onHold tells if the filter plays music now.
func (f *Filter) onHold() bool {
	return f.music != nil && f.held != nil && f.held() && !f.isData()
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
	if f.started && !f.isData() {
		wait := f.start
		if f.filling || f.onHold() {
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
			if f.started && f.onHold() {
				// The music plays on the timer in place of the source.
				r.f.Release()
				continue
			}
			if r.f.CN && f.isData() {
				r.f.Release() // a modem gets no noise
				continue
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
				if n := f.fill(format, f.gen); n != nil {
					return n, nil
				}
				continue
			}
			if f.modem != nil && !r.f.Event && !f.isData() && f.modem.Feed(r.f.Format.Codec, r.f.Payload) {
				if f.data.CompareAndSwap(false, true) && f.found != nil {
					f.found()
				}
			}
			return f.pass(r.f), nil
		case <-timer:
			var src Source = f.gen
			if f.onHold() {
				src, f.musicOn = f.music, true
			} else {
				f.endMusic()
			}
			if n := f.fill(format, src); n != nil {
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
		f.endMusic()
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

// idler is a music source that can stop to listen between holds.
type idler interface{ Idle() }

// endMusic tells the music that the hold ended.
func (f *Filter) endMusic() {
	if !f.musicOn {
		return
	}
	f.musicOn = false
	if i, ok := f.music.(idler); ok {
		i.Idle()
	}
}

// fill returns the next frame of noise or music, or nil if the format
// is not G.711.
//
//   - src: the generator or the music.
func (f *Filter) fill(format media.Format, src Source) *media.Frame {
	n := format.Samples()
	if n <= 0 || n > media.MaxPayload {
		return nil
	}
	fr := media.NewFrame(format, n)
	if !src.Fill(format.Codec, fr.Payload) {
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

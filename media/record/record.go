// Package record records the audio of a call to a stereo WAV file:
// one side of the call on the left channel, the other on the right.
//
// A Recorder places each frame by the time it came, so that the two
// sides stay in step. It counts samples while the frames of a side
// come without a gap, so jitter does not move the audio. A gap of more
// than 100 ms, for example on hold, is silence in the file.
package record

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/wav"
)

// The sides of a recording.
const (
	Left  = 0 // usually the caller
	Right = 1 // usually the called party
)

// Recorder writes the audio of the two sides of a call to a file.
type Recorder struct {
	mu    sync.Mutex
	f     *os.File
	w     *wav.Writer
	rate  int
	start time.Time
	now   func() time.Time // time.Now; tests change it
	pos   [2]int64         // the next sample of each side; -1 before its first frame
	base  int64            // the sample of buf[0:2]
	buf   []int16          // the samples from base that are not in the file yet, interleaved
	err   error            // the first write error
	// paused makes the recorder write silence in place of the audio,
	// for example while a caller says a card number.
	paused atomic.Bool
}

// window is how long, in seconds, a late side can still add audio
// before the file gets it.
const window = 1

// Create makes the file of a recording, and its folders.
//
//   - path: the file name.
//   - rate: the sample rate, 8000 for G.711.
func Create(path string, rate int) (*Recorder, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, err
	}
	w, err := wav.NewWriter(f, rate, 2)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Recorder{f: f, w: w, rate: rate, start: time.Now(), now: time.Now, pos: [2]int64{-1, -1}}, nil
}

// Tap returns an endpoint that gives each frame that it reads from ep
// to the recorder, on one side. The frames do not change.
//
//   - side: Left or Right.
func (r *Recorder) Tap(ep media.Endpoint, side int) media.Endpoint {
	return &tap{Endpoint: ep, r: r, side: side}
}

// tap is an endpoint that copies the audio that it reads to a recorder.
type tap struct {
	media.Endpoint
	r    *Recorder
	side int
}

// ReadFrame reads a frame and records it.
func (t *tap) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f, err := t.Endpoint.ReadFrame(ctx)
	if err == nil {
		t.r.add(t.side, f)
	}
	return f, err
}

// add places the audio of one frame in the buffer.
func (r *Recorder) add(side int, f *media.Frame) {
	if f.Event {
		return // the audio of a key press comes as silence
	}
	n := len(f.Payload)
	if f.CN {
		n = f.Format.Samples()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := int64(r.now().Sub(r.start)) * int64(r.rate) / int64(time.Second)
	p := r.pos[side]
	// A first frame, or a frame after a gap, starts at the time it came.
	if p < 0 || now-p > int64(r.rate)/10 || p-now > window*int64(r.rate) {
		p = now
	}
	r.pos[side] = p + int64(n)
	idx := int(p - r.base)
	if need := 2 * (idx + n); need > len(r.buf) {
		r.buf = append(r.buf, make([]int16, need-len(r.buf))...)
	}
	if !f.CN && !r.paused.Load() {
		decode := linear(f.Format.Codec)
		for i, b := range f.Payload {
			if j := idx + i; j >= 0 && decode != nil {
				r.buf[2*j+side] = decode(b)
			}
		}
	}
	r.flush(false)
}

// linear returns the decoder of a codec, or nil for a codec with no
// audio (CLEARMODE), which records as silence.
func linear(c media.Codec) func(byte) int16 {
	switch c {
	case media.CodecPCMU:
		return g711.DecodeULaw
	case media.CodecPCMA:
		return g711.DecodeALaw
	}
	return nil
}

// flush writes the samples that no side can change any more: before
// the slower side, but at most window seconds behind the faster side.
//
//   - all: write all the samples (at the end).
func (r *Recorder) flush(all bool) {
	// A side with no frame yet can still start in the window, so it
	// counts as the slowest side.
	hi, lo := max(r.pos[0], r.pos[1]), min(r.pos[0], r.pos[1])
	to := max(lo, hi-window*int64(r.rate))
	if all {
		to = hi
	}
	n := int(to - r.base)
	if n <= 0 {
		return
	}
	n = min(n, len(r.buf)/2)
	if r.err == nil {
		r.err = r.w.Write(r.buf[:2*n])
	}
	r.buf = r.buf[:copy(r.buf, r.buf[2*n:])]
	r.base += int64(n)
}

// Close writes the rest of the audio and closes the file. It returns
// the first write error.
func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flush(true)
	err := r.err
	if err == nil {
		err = r.w.Close()
	}
	if cerr := r.f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Pause makes the recorder write silence in place of the audio, or
// write the audio again. The two channels stay in step.
//
//   - on: true pauses, false resumes.
func (r *Recorder) Pause(on bool) { r.paused.Store(on) }

// Paused tells if the recorder writes silence now.
func (r *Recorder) Paused() bool { return r.paused.Load() }

// Name returns the file name.
func (r *Recorder) Name() string { return r.f.Name() }

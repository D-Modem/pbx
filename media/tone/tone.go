// Package tone makes call progress tones and plays sound to a call.
// The tones follow the North American plan (ANSI T1.401 and Bellcore
// GR-506).
package tone

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/cmplx"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// Source gives linear 16-bit samples at 8000 samples per second.
type Source interface {
	// Read fills p and returns the number of samples. A number less
	// than len(p) tells that the sound ended.
	Read(p []int16) int
}

// Tone is a cadence of one or two frequencies.
type Tone struct {
	Freqs []float64     // one or two frequencies in Hz
	Level float64       // the level of each frequency in dBm0, for example -13
	On    time.Duration // the time on; 0 for a tone that does not stop
	Off   time.Duration // the time off after each On
	Count int           // the number of cadences; 0 repeats until the player stops
}

// The usual tones.
var (
	Dial     = Tone{Freqs: []float64{350, 440}, Level: -13}
	Ringback = Tone{Freqs: []float64{440, 480}, Level: -19, On: 2 * time.Second, Off: 4 * time.Second}
	Busy     = Tone{Freqs: []float64{480, 620}, Level: -24, On: 500 * time.Millisecond, Off: 500 * time.Millisecond}
	Reorder  = Tone{Freqs: []float64{480, 620}, Level: -24, On: 250 * time.Millisecond, Off: 250 * time.Millisecond}
	// Beep asks the caller to key digits.
	Beep = Tone{Freqs: []float64{1000}, Level: -16, On: 200 * time.Millisecond, Off: 100 * time.Millisecond, Count: 1}
	// Accept tells the caller that the digits are correct.
	Accept = Tone{Freqs: []float64{1400}, Level: -16, On: 100 * time.Millisecond, Off: 60 * time.Millisecond, Count: 3}
	// Test is the 1004 Hz test tone at 0 dBm0. 1004 Hz is not a
	// divisor of 8000 Hz, so the tone tests all codes of the codec,
	// not only 8 of them.
	Test = Tone{Freqs: []float64{1004}, Level: 0}
)

// Named are the tones that Parse knows by name.
var Named = map[string]Tone{
	"dial":     Dial,
	"ringback": Ringback,
	"busy":     Busy,
	"reorder":  Reorder,
	"beep":     Beep,
	"accept":   Accept,
	"test":     Test,
	"quiet":    {},                                   // silence: a quiet termination (100 type)
	"ans":      {Freqs: []float64{2100}, Level: -12}, // V.25 answer tone, with no phase reversals
	"bell":     {Freqs: []float64{2225}, Level: -12}, // the answer tone of Bell 103 and Bell 212A
}

// Parse reads a tone: a name of Named, or one or two frequencies
// joined with "+" at -13 dBm0, for example "350+440".
//
//   - s: the name or the frequencies.
func Parse(s string) (Tone, error) {
	if t, ok := Named[s]; ok {
		return t, nil
	}
	t := Tone{Level: -13}
	for f := range strings.SplitSeq(s, "+") {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil || v <= 0 || v >= 4000 {
			return Tone{}, fmt.Errorf("tone: %q is not a tone name or a frequency below 4000 Hz", s)
		}
		t.Freqs = append(t.Freqs, v)
	}
	if len(t.Freqs) > 2 {
		return Tone{}, errors.New("tone: more than two frequencies")
	}
	return t, nil
}

// rate is the sample rate of the sources.
const rate = 8000

// fullScale is the peak of a 0 dBm0 sine in 16-bit linear: G.711 has
// its largest sine at +3.17 dBm0 (G.711 table 5).
var fullScale = 32767 / math.Pow(10, 3.17/20)

// Amplitude returns the peak of a sine at a level.
//
//   - dbm0: the level in dBm0.
func Amplitude(dbm0 float64) float64 { return fullScale * math.Pow(10, dbm0/20) }

// generator is the Source of a Tone. It keeps the phase, so that
// frames join with no click. Each frequency is a unit phasor that turns
// by a fixed step each sample: one complex multiply is much faster than
// math.Sin.
type generator struct {
	step  []complex128 // the turn of each frequency in one sample
	phase []complex128 // the current phasor of each frequency
	amp   float64
	on    int // samples on; 0 for always on
	off   int
	left  int // cadences left; -1 for no limit
	pos   int // the sample in the cadence
}

// Source returns a new Source of the tone.
func (t Tone) Source() Source {
	g := &generator{amp: Amplitude(t.Level), on: samples(t.On), off: samples(t.Off), left: -1}
	if t.Count > 0 {
		g.left = t.Count
	}
	for _, f := range t.Freqs {
		w := 2 * math.Pi * f / rate
		g.step = append(g.step, complex(math.Cos(w), math.Sin(w)))
		g.phase = append(g.phase, 1)
	}
	return g
}

// samples returns the number of samples in d.
func samples(d time.Duration) int { return int(d * rate / time.Second) }

// Read fills p with the tone.
func (g *generator) Read(p []int16) int {
	defer g.normalize()
	for i := range p {
		if g.on > 0 && g.pos == g.on+g.off {
			g.pos = 0
			if g.left > 0 {
				g.left--
			}
		}
		if g.left == 0 {
			return i
		}
		var v float64
		if g.on == 0 || g.pos < g.on {
			for k := range g.step {
				v += imag(g.phase[k])
				g.phase[k] *= g.step[k]
			}
		}
		p[i] = int16(v * g.amp)
		g.pos++
	}
	return len(p)
}

// normalize sets the length of each phasor to 1 again. Rounding
// errors change the length a little at each multiply.
func (g *generator) normalize() {
	for k, z := range g.phase {
		g.phase[k] = z / complex(cmplx.Abs(z), 0)
	}
}

// Samples returns a Source that plays a buffer of samples at 8000 Hz,
// for example speech. It does not change the buffer.
func Samples(s []int16) Source { return &buffer{s: s} }

// buffer is the Source of Samples.
type buffer struct{ s []int16 }

// Read copies the next samples.
func (b *buffer) Read(p []int16) int {
	n := copy(p, b.s)
	b.s = b.s[n:]
	return n
}

// Stream returns a Source that reads 16-bit little-endian samples at
// 8000 Hz from r, for example the output of a program. The Source
// ends at the end of r or at a read error.
func Stream(r io.Reader) Source { return &stream{r: bufio.NewReaderSize(r, 8192)} }

// stream is the Source of Stream.
type stream struct {
	r   *bufio.Reader
	buf []byte
}

// Read reads the next samples. A short read at the end of r gives the
// whole samples that it has.
func (s *stream) Read(p []int16) int {
	if cap(s.buf) < 2*len(p) {
		s.buf = make([]byte, 2*len(p))
	}
	n, _ := io.ReadFull(s.r, s.buf[:2*len(p)])
	for i := range n / 2 {
		p[i] = int16(binary.LittleEndian.Uint16(s.buf[2*i:]))
	}
	return n / 2
}

// Silence returns a Source of silence for a time.
func Silence(d time.Duration) Source { return &silence{left: samples(d)} }

// silence is the Source of Silence.
type silence struct{ left int }

// Read fills p with zeros until the time is over.
func (s *silence) Read(p []int16) int {
	n := min(len(p), s.left)
	clear(p[:n])
	s.left -= n
	return n
}

// Concat returns a Source that plays the sources one after the other.
func Concat(srcs ...Source) Source { return &concat{srcs: srcs} }

// concat is the Source of Concat.
type concat struct{ srcs []Source }

// Read fills p from the current source, and goes to the next source
// when it ends.
func (c *concat) Read(p []int16) int {
	n := 0
	for n < len(p) && len(c.srcs) > 0 {
		k := c.srcs[0].Read(p[n:])
		n += k
		if n < len(p) {
			c.srcs = c.srcs[1:]
		}
	}
	return n
}

// Player sends sound to an endpoint in real time. It keeps the RTP
// sequence number and timestamp between sounds, so that one player
// plays all the sounds of a call.
type Player struct {
	ep  media.Endpoint
	seq uint16
	ts  uint32
	buf []int16
}

// NewPlayer makes a player for an answered call.
//
//   - ep: the media of the call. Its codec must be PCMU or PCMA.
func NewPlayer(ep media.Endpoint) *Player {
	return &Player{ep: ep, buf: make([]int16, ep.Format().Samples())}
}

// Next returns the RTP sequence number and timestamp of the next frame
// of the player. Another writer of the same call starts from them, so
// that the far end sees no jump.
func (p *Player) Next() (seq uint16, ts uint32) { return p.seq, p.ts }

// Play sends the source until it ends, d is over, or ctx ends. It
// sends one frame each packet time. The last frame is filled with
// silence.
//
//   - src: the sound.
//   - d: the longest time to play; 0 for no limit.
func (p *Player) Play(ctx context.Context, src Source, d time.Duration) error {
	f := p.ep.Format()
	encode := g711.EncodeULaw
	if f.Codec == media.CodecPCMA {
		encode = g711.EncodeALaw
	}
	tick := time.NewTicker(f.Ptime)
	defer tick.Stop()
	frames := -1
	if d > 0 {
		frames = int((d + f.Ptime - 1) / f.Ptime)
	}
	for ; frames != 0; frames-- {
		n := src.Read(p.buf)
		clear(p.buf[n:])
		fr := media.NewFrame(f, len(p.buf))
		for i, s := range p.buf {
			fr.Payload[i] = encode(s)
		}
		fr.Seq, fr.Timestamp = p.seq, p.ts
		p.seq++
		p.ts += uint32(len(p.buf))
		if err := p.ep.WriteFrame(ctx, fr); err != nil {
			return err
		}
		if n < len(p.buf) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return nil
}

// Package mfr2 sends and detects the multifrequency tones of R2
// register signalling (ITU-T Q.441): two out of six frequencies. The
// forward tones (from the calling exchange) use 1380 to 1980 Hz; the
// backward tones (from the called exchange) use 540 to 1140 Hz.
//
// The package works on 16-bit linear samples at 8000 Hz.
package mfr2

import "math"

// Direction is the direction of a tone.
type Direction int

// The directions.
const (
	Forward  Direction = iota // from the calling side: 1380-1980 Hz
	Backward                  // from the called side: 1140-540 Hz
)

// freqs are the six frequencies of each direction, in Hz, in the order
// of Q.441: f0 to f5.
var freqs = [2][6]float64{
	{1380, 1500, 1620, 1740, 1860, 1980},
	{1140, 1020, 900, 780, 660, 540},
}

// pairs gives the two frequencies (f0 to f5) of the tones 1 to 15.
var pairs = [16][2]int{{},
	{0, 1}, {0, 2}, {1, 2}, {0, 3}, {1, 3}, {2, 3}, {0, 4}, {1, 4},
	{2, 4}, {3, 4}, {0, 5}, {1, 5}, {2, 5}, {3, 5}, {4, 5}}

// toneOf gives the tone of two frequencies, and 0 for none.
var toneOf = func() (t [6][6]int) {
	for n := 1; n < 16; n++ {
		a, b := pairs[n][0], pairs[n][1]
		t[a][b], t[b][a] = n, n
	}
	return t
}()

// Amplitude is the peak of each of the two sines of a tone: about
// -11.5 dBm0, for a tone of -8.5 dBm0.
const Amplitude = 6000

// Generator makes the sound of tones. It keeps the phase from one call
// to the next, so that a long tone has no clicks.
type Generator struct {
	dir   Direction
	tone  int
	phase [2]float64
	step  [2]float64
}

// NewGenerator makes a generator.
//
//   - dir: the direction of the tones that it sends.
func NewGenerator(dir Direction) *Generator { return &Generator{dir: dir} }

// Set changes the tone.
//
//   - tone: 1 to 15, or 0 for silence.
func (g *Generator) Set(tone int) {
	if tone < 0 || tone > 15 {
		tone = 0
	}
	if tone == g.tone {
		return
	}
	g.tone = tone
	if tone == 0 {
		return
	}
	for i, f := range pairs[tone] {
		g.step[i] = 2 * math.Pi * freqs[g.dir][f] / 8000
	}
}

// Tone returns the tone that the generator sends, or 0.
func (g *Generator) Tone() int { return g.tone }

// Read fills p with the sound of the tone, or with silence.
//
//   - p: the samples.
func (g *Generator) Read(p []int16) {
	if g.tone == 0 {
		clear(p)
		return
	}
	for i := range p {
		v := math.Sin(g.phase[0]) + math.Sin(g.phase[1])
		p[i] = int16(Amplitude * v)
		g.phase[0] += g.step[0]
		g.phase[1] += g.step[1]
	}
	g.phase[0] = math.Mod(g.phase[0], 2*math.Pi)
	g.phase[1] = math.Mod(g.phase[1], 2*math.Pi)
}

// Detection limits. The block of 160 samples (20 ms) gives bins of
// 50 Hz: the next frequency, 120 Hz away, is about 18 dB lower.
const (
	blockSize = 160
	// minPower is the lowest Goertzel power of each of the two
	// frequencies: a sine of about -35 dBm0.
	minPower = 1.0e9
	// maxTwist is the largest power ratio of the two frequencies: 7 dB.
	maxTwist = 5.0
	// minRatio is how much weaker each other frequency must be than
	// the second frequency: 10 dB.
	minRatio = 10.0
	// minPurity is the part of the block power that the two
	// frequencies must have.
	minPurity = 0.7
	// holdBlocks is how many blocks in a row must have the same tone
	// before the detector reports it (40 ms), and how many blocks with
	// another tone or none end it.
	holdBlocks = 2
)

// Detector finds the tones of one direction. It is for one direction
// of one channel, from one goroutine.
type Detector struct {
	coeff  [6]float64
	s1, s2 [6]float64
	energy float64
	n      int
	last   int // the tone of the last block
	count  int // the blocks in a row with last
	tone   int // the tone that the detector reports now
}

// NewDetector makes a detector.
//
//   - dir: the direction of the tones that it detects.
func NewDetector(dir Direction) *Detector {
	d := &Detector{}
	for i, f := range freqs[dir] {
		d.coeff[i] = 2 * math.Cos(2*math.Pi*f/8000)
	}
	return d
}

// Tone returns the tone that the detector hears now, or 0.
func (d *Detector) Tone() int { return d.tone }

// Write gives samples to the detector. It calls change each time that
// the tone changes: a new tone, or 0 when the tone stops.
//
//   - pcm: linear samples at 8000 samples per second.
//   - change: gets the new tone; it can be nil.
func (d *Detector) Write(pcm []int16, change func(tone int)) {
	for _, s := range pcm {
		x := float64(s)
		d.energy += x * x
		for i, c := range d.coeff {
			s0 := x + c*d.s1[i] - d.s2[i]
			d.s2[i], d.s1[i] = d.s1[i], s0
		}
		if d.n++; d.n == blockSize {
			d.block(change)
		}
	}
}

// block examines one full block and starts the next one.
//
//   - change: as in Write.
func (d *Detector) block(change func(int)) {
	var p [6]float64
	for i, c := range d.coeff {
		p[i] = d.s1[i]*d.s1[i] + d.s2[i]*d.s2[i] - c*d.s1[i]*d.s2[i]
	}
	t := classify(p, d.energy)
	d.s1, d.s2, d.energy, d.n = [6]float64{}, [6]float64{}, 0, 0
	if t == d.last {
		d.count++
	} else {
		d.last, d.count = t, 1
	}
	if d.count == holdBlocks && t != d.tone {
		d.tone = t
		if change != nil {
			change(t)
		}
	}
}

// classify returns the tone of a block, or 0.
//
//   - p: the Goertzel power of the six frequencies.
//   - energy: the sum of the squares of the block.
func classify(p [6]float64, energy float64) int {
	a, b := 0, 1
	if p[b] > p[a] {
		a, b = b, a
	}
	for i := 2; i < 6; i++ {
		switch {
		case p[i] > p[a]:
			a, b = i, a
		case p[i] > p[b]:
			b = i
		}
	}
	if p[b] < minPower || p[a] > maxTwist*p[b] {
		return 0
	}
	for i := range 6 {
		if i != a && i != b && p[i]*minRatio > p[b] {
			return 0
		}
	}
	// A pure sine of power P in a block of N samples has the energy
	// 2P/N.
	if (p[a]+p[b])*2/blockSize < minPurity*energy {
		return 0
	}
	return toneOf[a][b]
}

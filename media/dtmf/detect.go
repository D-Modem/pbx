package dtmf

import "math"

// The frequencies of the DTMF keys, in Hz (ITU-T Q.23): four rows and
// four columns.
var (
	rowFreqs = [4]float64{697, 770, 852, 941}
	colFreqs = [4]float64{1209, 1336, 1477, 1633}
	keyGrid  = [4][4]byte{
		{'1', '2', '3', 'A'},
		{'4', '5', '6', 'B'},
		{'7', '8', '9', 'C'},
		{'*', '0', '#', 'D'},
	}
)

// Detection limits. The block of 102 samples (12.75 ms) gives bins of
// 78 Hz: wide enough for a key that is 1.5 % off its frequency, and
// narrow enough to tell two rows apart (ITU-T Q.24).
const (
	blockSize = 102
	// minPower is the lowest power of each of the two tones, as the
	// Goertzel power of a sine of about -31 dBm0.
	minPower = 1.0e9
	// maxTwist is the largest power ratio of the two tones: 8 dB for
	// each direction.
	maxTwist = 6.3
	// minRatio is how much stronger the tone must be than each other
	// tone of its group: 6 dB.
	minRatio = 4.0
	// minPurity is the part of the block power that the two tones must
	// have. Speech and noise spread their power on many frequencies.
	minPurity = 0.7
	// holdBlocks is how many blocks in a row must have the same key
	// before the detector reports it (25.5 ms), and how many blocks
	// with no key end it.
	holdBlocks = 2
)

// goertzel is the coefficient of one frequency for a sample rate of
// 8000 Hz.
func goertzel(f float64) float64 { return 2 * math.Cos(2*math.Pi*f/8000) }

// coeffs are the Goertzel coefficients of the rows, then the columns.
var coeffs = func() (c [8]float64) {
	for i := range 4 {
		c[i] = goertzel(rowFreqs[i])
		c[4+i] = goertzel(colFreqs[i])
	}
	return c
}()

// Detector finds DTMF keys in linear audio at 8000 samples per second:
// the keys of an analog phone, which come as sound and not as RFC 4733
// events. It is for one direction of one call, from one goroutine.
type Detector struct {
	s1, s2 [8]float64 // the Goertzel state of each frequency
	energy float64    // the sum of the squares of the block
	n      int        // the samples in the block
	last   byte       // the key of the last block; 0 for none
	count  int        // the blocks in a row with key last
	down   byte       // the key that is pressed now; 0 for none
	off    int        // the blocks in a row with no key while down
}

// Write gives samples to the detector. It calls key one time for each
// key that starts.
//
//   - pcm: linear samples at 8000 samples per second.
//   - key: gets '0'-'9', '*', '#' or 'A'-'D'.
func (d *Detector) Write(pcm []int16, key func(byte)) {
	for _, s := range pcm {
		x := float64(s)
		d.energy += x * x
		for i, c := range coeffs {
			s0 := x + c*d.s1[i] - d.s2[i]
			d.s2[i], d.s1[i] = d.s1[i], s0
		}
		d.n++
		if d.n == blockSize {
			d.block(key)
		}
	}
}

// Down returns the key that is pressed now, or 0.
func (d *Detector) Down() byte { return d.down }

// block examines one full block and starts the next one.
//
//   - key: gets a key that starts.
func (d *Detector) block(key func(byte)) {
	var p [8]float64
	for i, c := range coeffs {
		p[i] = d.s1[i]*d.s1[i] + d.s2[i]*d.s2[i] - c*d.s1[i]*d.s2[i]
	}
	k := classify(p, d.energy)
	d.s1, d.s2, d.energy, d.n = [8]float64{}, [8]float64{}, 0, 0

	// A key starts after holdBlocks blocks with it, and ends after
	// holdBlocks blocks with no key or with another key.
	if k == d.last {
		d.count++
	} else {
		d.last, d.count = k, 1
	}
	switch {
	case d.down == 0 && k != 0 && d.count >= holdBlocks:
		d.down, d.off = k, 0
		key(k)
	case d.down != 0 && k != d.down:
		if d.off++; d.off >= holdBlocks {
			d.down = 0
		}
	case d.down != 0:
		d.off = 0
	}
}

// classify returns the key of a block, or 0 if the block has no valid
// key.
//
//   - p: the Goertzel power of the rows, then the columns.
//   - energy: the sum of the squares of the block.
func classify(p [8]float64, energy float64) byte {
	row, col := strongest(p[:4]), strongest(p[4:])
	pr, pc := p[row], p[4+col]
	if pr < minPower || pc < minPower || pr > maxTwist*pc || pc > maxTwist*pr {
		return 0
	}
	for i := range 4 {
		if (i != row && p[i]*minRatio > pr) || (i != col && p[4+i]*minRatio > pc) {
			return 0
		}
	}
	// A pure sine of power P in a block of N samples has the energy
	// 2P/N: compare the two tones with all the energy of the block.
	if (pr+pc)*2/blockSize < minPurity*energy {
		return 0
	}
	return keyGrid[row][col]
}

// strongest returns the index of the largest value.
func strongest(p []float64) int {
	best := 0
	for i := 1; i < len(p); i++ {
		if p[i] > p[best] {
			best = i
		}
	}
	return best
}

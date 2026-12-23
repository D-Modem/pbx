package asr

import "time"

// Detector finds the end of an answer in the audio of a caller: it
// tells when the caller spoke and then stayed quiet, or did not speak
// at all. It measures the level of each block of 20 ms.
type Detector struct {
	// Level is the lowest RMS level of speech, in sample units; 0
	// uses 400 (about -38 dBFS).
	Level int
	// Silence is the quiet time after speech that ends the answer;
	// 0 uses 1.5 s.
	Silence time.Duration
	// NoInput is the time without speech that ends the wait; 0 uses
	// 5 s.
	NoInput time.Duration

	block   []int16 // the samples of the current block
	heard   int     // blocks of speech
	quiet   int     // blocks of quiet since the last speech
	elapsed int     // all blocks
}

// blockSize is the number of samples in one block of 20 ms.
const blockSize = Rate / 50

// Feed adds samples and tells if the answer is complete.
//
//   - p: 16-bit samples at Rate.
func (d *Detector) Feed(p []int16) (done bool) {
	for len(p) > 0 {
		n := min(blockSize-len(d.block), len(p))
		d.block = append(d.block, p[:n]...)
		p = p[n:]
		if len(d.block) == blockSize {
			done = d.measure() || done
			d.block = d.block[:0]
		}
	}
	return done
}

// Heard tells if the caller spoke.
func (d *Detector) Heard() bool { return d.heard > 0 }

// measure looks at one full block and tells if the answer is complete.
func (d *Detector) measure() bool {
	var sum int64
	for _, s := range d.block {
		sum += int64(s) * int64(s)
	}
	level := int64(d.Level)
	if level <= 0 {
		level = 400
	}
	d.elapsed++
	// The mean square is compared with the square of the level, so no
	// square root is necessary.
	if sum/blockSize >= level*level {
		d.heard++
		d.quiet = 0
	} else {
		d.quiet++
	}
	if d.heard == 0 {
		return d.elapsed >= blocks(d.NoInput, 5*time.Second)
	}
	return d.quiet >= blocks(d.Silence, 1500*time.Millisecond)
}

// blocks returns the number of blocks in d, or in def if d is 0.
func blocks(d, def time.Duration) int {
	if d <= 0 {
		d = def
	}
	return int(d / (20 * time.Millisecond))
}

package baudot

import "math/cmplx"

// The filters of the decoder.
const (
	// window is the length of the tone filters: 5 ms. The response of a
	// filter has nulls at each 200 Hz from its tone, so the other tone
	// (400 Hz away) gives no output.
	window = 40
	// carrierPower is the filter output of the weakest tone that the
	// decoder takes: an amplitude of 150 (about -46 dBm0).
	carrierPower = (150 * window / 2) * (150 * window / 2)
)

// filter measures the power of one tone in the last window samples:
// it mixes the samples down to 0 Hz and sums them.
type filter struct {
	osc  complex128
	step complex128 // the conjugate of the phase step of the tone
	ring [window]complex128
	i    int
	sum  complex128
}

// add takes one sample and returns the power of the tone.
func (f *filter) add(x float64) float64 {
	v := complex(x, 0) * f.osc
	f.osc *= f.step
	f.sum += v - f.ring[f.i]
	f.ring[f.i] = v
	if f.i++; f.i == window {
		f.i = 0
		f.osc /= complex(cmplx.Abs(f.osc), 0) // no drift of the level
	}
	return real(f.sum)*real(f.sum) + imag(f.sum)*imag(f.sum)
}

// The states of the receiver of a character.
const (
	waitStart = iota // the line is idle, or has the mark tone
	inStart          // a start bit begins: check it at its middle
	inData           // the data bits
	inStop           // the stop bit
)

// Decoder gets the characters of a TTY from its sound.
type Decoder struct {
	mark, space filter
	state       int
	count       int  // samples in the state
	code, n     byte // the data bits so far, and their count
	set         set  // the set of the last shift
	carrier     bool // a TTY tone is on now
}

// NewDecoder returns a decoder. Before the first shift, it reads
// letters.
func NewDecoder() *Decoder {
	return &Decoder{
		mark:  filter{osc: 1, step: cmplx.Conj(markStep)},
		space: filter{osc: 1, step: cmplx.Conj(spaceStep)},
		set:   setLetters,
	}
}

// Carrier tells if the last sample had a TTY tone: the other side
// sends now.
func (d *Decoder) Carrier() bool { return d.carrier }

// Write reads samples, and appends the characters that end in them
// to out. A line end is CR and LF, as the TTY sends them; a bell is
// '\a'.
func (d *Decoder) Write(samples []int16, out []byte) []byte {
	for _, s := range samples {
		m, sp := d.mark.add(float64(s)), d.space.add(float64(s))
		d.carrier = max(m, sp) >= carrierPower
		one := m > sp
		d.count++
		switch d.state {
		case waitStart:
			if d.carrier && !one {
				d.state, d.count = inStart, 0
			}
		case inStart:
			if d.count < BitLen/2 {
				break
			}
			if d.carrier && !one {
				d.state, d.count, d.code, d.n = inData, 0, 0, 0
			} else {
				d.state = waitStart // noise, not a start bit
			}
		case inData:
			if d.count < BitLen {
				break
			}
			if one {
				d.code |= 1 << d.n
			}
			d.count = 0
			if d.n++; d.n == 5 {
				d.state = inStop
			}
		case inStop:
			if d.count < BitLen {
				break
			}
			d.state = waitStart
			if one && d.carrier {
				out = d.char(d.code, out)
			}
		}
	}
	return out
}

// char applies a shift, or appends the character of a code.
func (d *Decoder) char(code byte, out []byte) []byte {
	switch code {
	case codeLtrs:
		d.set = setLetters
	case codeFigs:
		d.set = setFigures
	default:
		ch := letters[code]
		if d.set == setFigures {
			ch = figures[code]
		}
		if ch != 0 {
			out = append(out, ch)
		}
	}
	return out
}

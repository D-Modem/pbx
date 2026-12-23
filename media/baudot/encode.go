package baudot

import (
	"math"
	"math/cmplx"
)

// The timing and the level of the sound that Encode makes.
const (
	leadIn    = 150 * Rate / 1000 // samples of mark before the first character
	hangOver  = 75 * Rate / 1000  // samples of mark after the last character
	amplitude = 7000              // about -13 dBm0, in the range of TIA-825-A
)

// The phase steps of the two tones, for one sample.
var (
	markStep  = cmplx.Rect(1, 2*math.Pi*MarkFreq/Rate)
	spaceStep = cmplx.Rect(1, 2*math.Pi*SpaceFreq/Rate)
)

// Encoder makes the sound of text. The phase of the tone continues
// from one bit to the next, so that the sound has no clicks.
type Encoder struct {
	osc   complex128 // the phase of the tone
	set   set        // the set of the last character sent
	space bool       // the last character was a space
	out   []int16
}

// NewEncoder returns an encoder.
func NewEncoder() *Encoder { return &Encoder{osc: 1} }

// Encode returns the sound of text: mark tone for 150 ms, the
// characters, and mark tone for 75 ms. The first character sends its
// shift, because the receiver can have the other set.
//
//   - text: lowercase letters change to uppercase, a line end becomes
//     CR LF, and a character with no code is dropped.
//
// The returned slice is valid until the next call.
func (e *Encoder) Encode(text string) []int16 {
	e.out, e.set, e.space = e.out[:0], setNone, false
	e.tone(markStep, leadIn)
	for i := 0; i < len(text); i++ {
		ch := text[i]
		switch {
		case ch == '\r' && i+1 < len(text) && text[i+1] == '\n':
			continue // the '\n' sends CR LF
		case ch == '\n':
			e.char('\r')
		case ch >= 'a' && ch <= 'z':
			ch -= 'a' - 'A'
		}
		e.char(ch)
	}
	e.tone(markStep, hangOver)
	return e.out
}

// char adds one character, after its shift if it needs one. Some TTYs
// go back to letters after a space, so a figure after a space sends
// the figures shift again.
func (e *Encoder) char(ch byte) {
	if ch >= 128 || encoding[ch].set == setNone {
		return
	}
	s := encoding[ch]
	switch {
	case s.set == setLetters && e.set != setLetters:
		e.code(codeLtrs)
		e.set = setLetters
	case s.set == setFigures && (e.set != setFigures || e.space):
		e.code(codeFigs)
		e.set = setFigures
	case s.set == setBoth && e.set == setNone:
		e.code(codeLtrs)
		e.set = setLetters
	}
	e.code(s.code)
	e.space = ch == ' '
}

// code adds the bits of one code: start bit, five data bits with the
// lowest first, and the stop bits.
func (e *Encoder) code(c byte) {
	e.tone(spaceStep, BitLen)
	for b := range 5 {
		if c>>b&1 == 1 {
			e.tone(markStep, BitLen)
		} else {
			e.tone(spaceStep, BitLen)
		}
	}
	e.tone(markStep, stopLen)
}

// tone adds n samples of one tone.
func (e *Encoder) tone(step complex128, n int) {
	for range n {
		e.out = append(e.out, int16(amplitude*imag(e.osc)))
		e.osc *= step
	}
	e.osc /= complex(cmplx.Abs(e.osc), 0) // no drift of the level
}

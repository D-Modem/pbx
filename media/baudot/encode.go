package baudot

import (
	"math"
	"math/cmplx"
)

// The timing of the sound that Encode makes.
const (
	leadIn   = 150 * Rate / 1000 // samples of mark before the first character
	hangOver = 75 * Rate / 1000  // samples of mark after the last character
)

// Encoder makes the sound of text. The phase of the tone continues
// from one bit to the next, so that the sound has no clicks.
type Encoder struct {
	p                   Profile
	markStep, spaceStep complex128 // the phase steps of the two tones, for one sample
	osc                 complex128 // the phase of the tone
	set                 set        // the set of the last character sent
	space               bool       // the last character was a space
	out                 []int16
}

// NewEncoder returns an encoder for a US TTY.
func NewEncoder() *Encoder { return NewEncoderFor(TTY) }

// NewEncoderFor returns an encoder for a profile.
//
//   - p: the profile.
func NewEncoderFor(p Profile) *Encoder {
	return &Encoder{p: p, osc: 1, markStep: cmplx.Rect(1, 2*math.Pi*p.TxMark/Rate),
		spaceStep: cmplx.Rect(1, 2*math.Pi*p.TxSpace/Rate)}
}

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
	e.tone(e.markStep, leadIn)
	e.text(text)
	e.tone(e.markStep, hangOver)
	return e.out
}

// Queue adds the sound of text to the queue of a continuous stream,
// for a full duplex line. The set of the receiver stays from one call
// to the next. Read takes the sound.
//
//   - text: as in Encode.
func (e *Encoder) Queue(text string) { e.text(text) }

// Read gives the next n samples of the stream: the queued sound, then
// the mark tone when the queue is empty.
//
//   - n: the number of samples.
func (e *Encoder) Read(n int) []int16 {
	if len(e.out) < n {
		e.tone(e.markStep, n-len(e.out))
	}
	frame := make([]int16, n)
	copy(frame, e.out)
	e.out = e.out[:copy(e.out, e.out[n:])]
	return frame
}

// Pending gives the number of queued samples that Read did not take.
func (e *Encoder) Pending() int { return len(e.out) }

// text adds the characters of text.
//
//   - text: as in Encode.
func (e *Encoder) text(text string) {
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
}

// char adds one character, after its shift if it needs one. With
// ShiftAfterSpace, a figure after a space sends the figures shift
// again.
//
//   - ch: an ASCII character.
func (e *Encoder) char(ch byte) {
	enc := &e.p.Charset.encoding
	if ch >= 128 || enc[ch].set == setNone {
		return
	}
	s := enc[ch]
	switch {
	case s.set == setLetters && e.set != setLetters:
		e.code(codeLtrs)
		e.set = setLetters
	case s.set == setFigures && (e.set != setFigures || (e.space && e.p.ShiftAfterSpace)):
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
//
//   - c: the 5-bit code.
func (e *Encoder) code(c byte) {
	e.tone(e.spaceStep, e.p.BitLen)
	for b := range 5 {
		if c>>b&1 == 1 {
			e.tone(e.markStep, e.p.BitLen)
		} else {
			e.tone(e.spaceStep, e.p.BitLen)
		}
	}
	e.tone(e.markStep, e.p.StopLen)
}

// tone adds n samples of one tone.
//
//   - step: the phase step of the tone.
//   - n: the number of samples.
func (e *Encoder) tone(step complex128, n int) {
	for range n {
		e.out = append(e.out, int16(e.p.Amplitude*imag(e.osc)))
		e.osc *= step
	}
	e.osc /= complex(cmplx.Abs(e.osc), 0) // no drift of the level
}

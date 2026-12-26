// Package baudot sends and receives 5-bit start-stop text as FSK
// sound: the text of a TTY (TDD), the text telephone of deaf and
// hard-of-hearing people in the USA (TIA-825-A, ITU-T V.18 annex A),
// and the text of a telex teleprinter on an ED1000 line.
//
// A Profile gives the speed, the tones and the character set. Each
// character has one start bit (space), five data bits with the lowest
// bit first, and 1.5 stop bits (mark).
//
// The package works on 16-bit linear samples at 8000 Hz.
package baudot

// Rate is the sample rate: samples each second.
const Rate = 8000

// The signal of a TTY (the TTY profile), for the tests.
const (
	MarkFreq  = 1400 // Hz: a 1 bit, and the line before and after the characters
	SpaceFreq = 1800 // Hz: a 0 bit
	BitLen    = 176  // samples of one bit: 22 ms at 45.45 baud
	stopLen   = 264  // samples of the 1.5 stop bits
)

// The shift codes. A sender sends one before the characters of the
// other set.
const (
	codeFigs = 27 // the next characters are figures
	codeLtrs = 31 // the next characters are letters
)

// WRU is the character of the "who are you" code (figures D in ITA2).
// The receiver answers with its answerback.
const WRU = 0x05

// Charset is a character set of the 5-bit code: the character of each
// code in the letters set and in the figures set. A 0 has no
// character: the code is a shift or not used.
type Charset struct {
	letters, figures [32]byte
	encoding         [128]symbol
}

// The letters of the US TTY set and of ITA2 are the same.
var letters = [32]byte{0, 'E', '\n', 'A', ' ', 'S', 'I', 'U', '\r', 'D', 'R', 'J', 'N', 'F', 'C', 'K',
	'T', 'Z', 'L', 'W', 'H', 'Y', 'P', 'Q', 'O', 'B', 'G', 0, 'M', 'X', 'V', 0}

// The character sets.
var (
	// US is the set of a US TTY.
	US = newCharset(letters, [32]byte{0, '3', '\n', '-', ' ', '\a', '8', '7', '\r', '$', '4', '\'', ',', '!', ':', '(',
		'5', '"', ')', '2', '=', '6', '0', '1', '9', '?', '+', 0, '.', '/', ';', 0})
	// ITA2 is International Telegraph Alphabet No. 2 (ITU-T S.1), the
	// set of telex. The codes for national use (F, G and H) have no
	// character. Figures D is WRU.
	ITA2 = newCharset(letters, [32]byte{0, '3', '\n', '-', ' ', '\'', '8', '7', '\r', WRU, '4', '\a', ',', 0, ':', '(',
		'5', '+', ')', '2', 0, '6', '0', '1', '9', '?', 0, 0, '.', '/', '=', 0})
)

// set is a character set of the code: letters or figures.
type set uint8

const (
	setNone    set = iota // not known: the next character sends its shift
	setLetters            // A-Z, and LF, space and CR
	setFigures            // digits and signs, and LF, space and CR
	setBoth               // LF, space and CR: in the two sets
)

// symbol is the code of an ASCII character and the set that has it.
type symbol struct {
	code byte
	set  set // setNone: the character has no code
}

// newCharset makes a character set and its table for the encoder.
//
//   - letters, figures: the character of each code.
func newCharset(letters, figures [32]byte) *Charset {
	c := &Charset{letters: letters, figures: figures}
	for code, ch := range letters {
		if ch != 0 {
			c.encoding[ch] = symbol{byte(code), setLetters}
		}
	}
	for code, ch := range figures {
		switch {
		case ch == 0:
		case c.encoding[ch].set == setLetters:
			c.encoding[ch].set = setBoth
		default:
			c.encoding[ch] = symbol{byte(code), setFigures}
		}
	}
	return c
}

// Code gives the 5-bit codes of text, with the shifts. The first
// character sends its shift. Lowercase letters change to uppercase, and
// a character with no code is dropped.
//
//   - text: the text.
//   - cur: the set of the receiver: 0 when it is not known, 1 for
//     letters, 2 for figures. The result gives the set after the text.
func (c *Charset) Code(text string, cur int) ([]byte, int) {
	var out []byte
	s := set(cur)
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		if ch >= 128 || c.encoding[ch].set == setNone {
			continue
		}
		sym := c.encoding[ch]
		switch {
		case sym.set == setLetters && s != setLetters:
			out, s = append(out, codeLtrs), setLetters
		case sym.set == setFigures && s != setFigures:
			out, s = append(out, codeFigs), setFigures
		case sym.set == setBoth && s == setNone:
			out, s = append(out, codeLtrs), setLetters
		}
		out = append(out, sym.code)
	}
	return out, int(s)
}

// Text gives the characters of 5-bit codes.
//
//   - codes: the codes; each has 5 bits.
//   - cur: the set before the codes, as in Code (0 reads letters). The
//     result gives the set after the codes.
func (c *Charset) Text(codes []byte, cur int) (string, int) {
	var out []byte
	s := set(cur)
	for _, code := range codes {
		out, s = c.char(code&0x1f, s, out)
	}
	return string(out), int(s)
}

// char applies a shift, or appends the character of a code.
//
//   - code: the 5-bit code.
//   - s: the current set.
//   - out: the text so far.
func (c *Charset) char(code byte, s set, out []byte) ([]byte, set) {
	switch code {
	case codeLtrs:
		return out, setLetters
	case codeFigs:
		return out, setFigures
	}
	ch := c.letters[code]
	if s == setFigures {
		ch = c.figures[code]
	}
	if ch != 0 {
		out = append(out, ch)
	}
	return out, s
}

// Profile is the signal of one kind of terminal.
type Profile struct {
	// BitLen and StopLen are the samples of one bit and of the stop
	// bits.
	BitLen, StopLen int
	// TxMark and TxSpace are the tones that D-PBX sends, in Hz;
	// RxMark and RxSpace are the tones that it receives.
	TxMark, TxSpace, RxMark, RxSpace float64
	// Charset is the character set.
	Charset *Charset
	// ShiftAfterSpace sends the figures shift again after a space, for
	// a TTY that goes back to letters after a space.
	ShiftAfterSpace bool
	// Amplitude is the peak level of the sound that D-PBX sends.
	Amplitude float64
}

// The profiles.
var (
	// TTY is a US TTY: 45.45 baud, 1400 and 1800 Hz in each direction,
	// half duplex.
	TTY = Profile{BitLen: BitLen, StopLen: stopLen, TxMark: MarkFreq, TxSpace: SpaceFreq,
		RxMark: MarkFreq, RxSpace: SpaceFreq, Charset: US, ShiftAfterSpace: true, Amplitude: 7000}
	// ED1000 is the exchange side of a telex teleprinter line with the
	// ED1000 signal: 50 baud, full duplex. The exchange sends 700 Hz
	// (mark) and 500 Hz (space); the teleprinter sends 3150 Hz and
	// 2250 Hz.
	ED1000 = Profile{BitLen: 160, StopLen: 240, TxMark: 700, TxSpace: 500,
		RxMark: 3150, RxSpace: 2250, Charset: ITA2, Amplitude: 4500}
	// Teleprinter is the other side of an ED1000 line: the teleprinter.
	// The tests use it.
	Teleprinter = Profile{BitLen: 160, StopLen: 240, TxMark: 3150, TxSpace: 2250,
		RxMark: 700, RxSpace: 500, Charset: ITA2, Amplitude: 4500}
)

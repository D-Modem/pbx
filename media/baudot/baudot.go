// Package baudot sends and receives the text of a TTY (TDD), the text
// telephone of deaf and hard-of-hearing people in the USA (TIA-825-A,
// ITU-T V.18 annex A). A TTY sends 5-bit Baudot characters at 45.45
// baud with FSK: 1400 Hz for a 1 (mark) and 1800 Hz for a 0 (space).
// Each character has one start bit (space), five data bits with the
// lowest bit first, and 1.5 stop bits (mark). The line is half duplex:
// one side types at a time.
//
// The package works on 16-bit linear samples at 8000 Hz.
package baudot

// The signal of a TTY.
const (
	Rate      = 8000 // samples each second
	MarkFreq  = 1400 // Hz: a 1 bit, and the line before and after the characters
	SpaceFreq = 1800 // Hz: a 0 bit
	BitLen    = 176  // samples of one bit: 22 ms at 45.45 baud
	stopLen   = 264  // samples of the 1.5 stop bits
)

// The shift codes. A TTY sends one before the characters of the other
// set.
const (
	codeFigs = 27 // the next characters are figures
	codeLtrs = 31 // the next characters are letters
)

// The characters of the codes, in the US TTY set. A 0 has no
// character: the code is a shift or not used.
var (
	letters = [32]byte{0, 'E', '\n', 'A', ' ', 'S', 'I', 'U', '\r', 'D', 'R', 'J', 'N', 'F', 'C', 'K',
		'T', 'Z', 'L', 'W', 'H', 'Y', 'P', 'Q', 'O', 'B', 'G', 0, 'M', 'X', 'V', 0}
	figures = [32]byte{0, '3', '\n', '-', ' ', '\a', '8', '7', '\r', '$', '4', '\'', ',', '!', ':', '(',
		'5', '"', ')', '2', '=', '6', '0', '1', '9', '?', '+', 0, '.', '/', ';', 0}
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

// encoding is the symbol of each ASCII character.
var encoding [128]symbol

func init() {
	for c, ch := range letters {
		if ch != 0 {
			encoding[ch] = symbol{byte(c), setLetters}
		}
	}
	for c, ch := range figures {
		switch {
		case ch == 0:
		case encoding[ch].set == setLetters:
			encoding[ch].set = setBoth
		default:
			encoding[ch] = symbol{byte(c), setFigures}
		}
	}
}

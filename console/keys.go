package console

import (
	"strings"
	"unicode/utf8"
)

// Key is a key of the keyboard that is not a printable character.
type Key int

// The keys that the console uses. KeyRune is a printable character.
const (
	KeyNone Key = iota
	KeyRune
	KeyEnter
	KeyEsc
	KeyBackspace
	KeyTab
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyPgUp
	KeyPgDn
	KeyF1
	KeyF2
	KeyF3
	KeyF4
	KeyF11
	KeyF12
)

// Event is one key press.
type Event struct {
	Key  Key
	Rune rune // the character, for KeyRune
}

// seqs are the escape sequences of the keys. The Linux console, xterm
// and rxvt send different sequences for the function keys.
var seqs = map[string]Key{
	"[A": KeyUp, "[B": KeyDown, "[C": KeyRight, "[D": KeyLeft,
	"OA": KeyUp, "OB": KeyDown, "OC": KeyRight, "OD": KeyLeft,
	"[5~": KeyPgUp, "[6~": KeyPgDn,
	"[[A": KeyF1, "OP": KeyF1, "[11~": KeyF1,
	"[[B": KeyF2, "OQ": KeyF2, "[12~": KeyF2,
	"[[C": KeyF3, "OR": KeyF3, "[13~": KeyF3,
	"[[D": KeyF4, "OS": KeyF4, "[14~": KeyF4,
	"[23~": KeyF11, "[24~": KeyF12,
}

// Decode splits the bytes of one read from the terminal into key
// presses. An unknown escape sequence is dropped. An ESC at the end of
// the bytes is the Esc key: a terminal sends a sequence in one write.
//
//   - b: the bytes.
func Decode(b []byte) []Event {
	var out []Event
	s := string(b)
	for len(s) > 0 {
		switch c := s[0]; {
		case c == 0x1b:
			if len(s) == 1 || (s[1] != '[' && s[1] != 'O') {
				out = append(out, Event{Key: KeyEsc})
				s = s[1:]
				continue
			}
			// A sequence ends at its first letter or "~", after the
			// two bytes of its start.
			end := strings.IndexFunc(s[2:], func(r rune) bool {
				return r == '~' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
			})
			if end < 0 {
				return out
			}
			n := 2 + end + 1
			if k, ok := seqs[s[1:n]]; ok {
				out = append(out, Event{Key: k})
			}
			s = s[n:]
		case c == '\r' || c == '\n':
			out = append(out, Event{Key: KeyEnter})
			s = s[1:]
		case c == 0x7f || c == 0x08:
			out = append(out, Event{Key: KeyBackspace})
			s = s[1:]
		case c == '\t':
			out = append(out, Event{Key: KeyTab})
			s = s[1:]
		case c < 0x20:
			s = s[1:]
		default:
			r, n := utf8.DecodeRuneInString(s)
			out = append(out, Event{Key: KeyRune, Rune: r})
			s = s[n:]
		}
	}
	return out
}

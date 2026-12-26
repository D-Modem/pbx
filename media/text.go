package media

import "context"

// The control characters of real-time text (ITU-T T.140 section 6).
const (
	// TextErase removes the last character that the far end shows.
	TextErase = '\b'
	// TextNewLine ends a line (LINE SEPARATOR). A sender can also
	// send CR LF.
	TextNewLine = '\u2028'
	// TextLost marks text that the network lost (RFC 4103 section 5.4).
	TextLost = '\ufffd'
	// textBOM is a zero width no-break space. A sender can send it at
	// the start; a receiver ignores it.
	textBOM = '\ufeff'
)

// TextEndpoint is a source and sink of real-time text (RTT): the
// characters that a person types, at the time that they type them.
// The text is UTF-8. It can have TextErase and TextNewLine.
type TextEndpoint interface {
	// ReadText returns the next characters that the far end typed.
	ReadText(ctx context.Context) (string, error)
	// WriteText sends characters to the far end.
	WriteText(ctx context.Context, text string) error
}

// RelayText connects two text endpoints in both directions until ctx is
// cancelled or one direction stops. It returns the error of the
// direction that stopped first.
func RelayText(ctx context.Context, a, b TextEndpoint) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 2)
	relay := func(src, dst TextEndpoint) {
		for {
			t, err := src.ReadText(ctx)
			if err == nil {
				err = dst.WriteText(ctx, t)
			}
			if err != nil {
				errs <- err
				return
			}
		}
	}
	go relay(a, b)
	go relay(b, a)
	err := <-errs
	cancel()
	<-errs
	return err
}

// TextLine collects the characters of real-time text into lines, for a
// medium that has no real time: for example a text message. It
// applies TextErase to the line that is not complete.
type TextLine struct {
	line    []rune
	afterCR bool // the last character was CR: an LF next is part of the line end
}

// Write adds characters and returns the lines that they complete,
// without the line ends. CR LF, CR, LF and TextNewLine end a line.
//
//   - text: the characters, as ReadText gives them.
func (l *TextLine) Write(text string) (lines []string) {
	for _, r := range text {
		cr := l.afterCR
		l.afterCR = r == '\r'
		switch r {
		case TextErase:
			if n := len(l.line); n > 0 {
				l.line = l.line[:n-1]
			}
		case '\n':
			if !cr {
				lines = append(lines, l.Flush())
			}
		case '\r', TextNewLine:
			lines = append(lines, l.Flush())
		case textBOM:
		default:
			l.line = append(l.line, r)
		}
	}
	return lines
}

// Pending returns the characters of the line that is not complete.
func (l *TextLine) Pending() string { return string(l.line) }

// Flush returns the line that is not complete and starts a new line.
func (l *TextLine) Flush() string {
	s := string(l.line)
	l.line = l.line[:0]
	return s
}

package telex

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
)

// party is one end of a telex connection: an i-Telex peer, a
// teleprinter on a line, or an inbox. A party reads and writes text in
// the ASCII form of ITA2: uppercase letters, figures, CR, LF, BEL
// ("\a") and WRU ("\x05").
type party interface {
	// read returns the next text that the party sends. io.EOF tells
	// that the party ended the connection; a *rejectError tells that
	// the party refused it.
	//
	//   - ctx: ends the wait.
	read(ctx context.Context) (string, error)
	// write sends text to the party.
	//
	//   - ctx: ends the wait when the party is slow.
	//   - text: the text.
	write(ctx context.Context, text string) error
	// backlog gives the number of characters that write took and that
	// the party did not print yet.
	backlog() int
	// close ends the party. It waits until the party printed its
	// backlog, for a short time.
	//
	//   - reason: empty for a normal end, else a reject reason of
	//     i-Telex, for example "occ".
	close(reason string)
}

// starter is a party that runs goroutines during a connection: the
// sound of a line, or the heartbeat of an i-Telex peer.
type starter interface {
	// start starts the goroutines. They stop when ctx ends.
	//
	//   - ctx: the connection.
	//   - printed: gives the backlog of the other party, for the
	//     acknowledgements of i-Telex.
	start(ctx context.Context, printed func() int)
}

// rejectError tells that a party refused the connection.
type rejectError struct{ reason string }

// Error returns the reason.
func (e *rejectError) Error() string { return "telex: rejected: " + e.reason }

// reasonOf gives the reject reason of an error, and "" for none.
//
//   - err: the error of read.
func reasonOf(err error) string {
	var r *rejectError
	if errors.As(err, &r) {
		return r.reason
	}
	return ""
}

// bridge copies text between two parties until one of them ends. Then
// it closes the two parties.
//
//   - ctx: the connection; cancel it to end the bridge.
//   - a, b: the parties.
func bridge(ctx context.Context, a, b party) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for _, p := range []struct{ self, other party }{{a, b}, {b, a}} {
		if s, ok := p.self.(starter); ok {
			s.start(ctx, p.other.backlog)
		}
	}
	errs := make(chan error, 2)
	copyText := func(src, dst party) {
		for {
			text, err := src.read(ctx)
			if err != nil {
				errs <- err
				return
			}
			if err := dst.write(ctx, text); err != nil {
				errs <- io.EOF
				return
			}
		}
	}
	go copyText(a, b)
	go copyText(b, a)
	reason := reasonOf(<-errs)
	a.close(reason)
	b.close(reason)
	cancel()
	<-errs
}

// endMark is the text that ends a message from a teleprinter.
const endMark = "NNNN"

// The answers of an inbox to NNNN.
const (
	textDelivered = "\r\nOK\r\n"
	textFailed    = "\r\nERR\r\n"
)

// sink is an inbox party: it collects the text of the peer, and gives
// it to deliver at NNNN or when the connection ends. It answers WRU
// with the answerback, and NNNN with OK or ERR.
type sink struct {
	answerback string

	mu      sync.Mutex
	deliver func(text string) error // nil after the delivery
	text    strings.Builder
	replies chan string   // the answers to the peer
	done    chan struct{} // closed after NNNN or close
}

// newSink makes an inbox party.
//
//   - answerback: the answer to WRU.
//   - deliver: sends the text, one time. An empty text is not sent.
func newSink(answerback string, deliver func(text string) error) *sink {
	return &sink{answerback: answerback, deliver: deliver,
		replies: make(chan string, 8), done: make(chan struct{})}
}

// read returns the answers of the inbox, and io.EOF after NNNN.
//
//   - ctx: ends the wait.
func (s *sink) read(ctx context.Context) (string, error) {
	select {
	case r := <-s.replies:
		return r, nil
	default:
	}
	select {
	case r := <-s.replies:
		return r, nil
	case <-s.done:
		select {
		case r := <-s.replies:
			return r, nil
		default:
			return "", io.EOF
		}
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// reply queues an answer to the peer.
//
//   - text: the answer.
func (s *sink) reply(text string) {
	select {
	case s.replies <- text:
	default: // the peer sends WRU too fast
	}
}

// write adds text to the message. WRU is not in the message. NNNN
// delivers the message and ends the connection.
//
//   - text: the text of the peer.
func (s *sink) write(_ context.Context, text string) error {
	for range strings.Count(text, "\x05") {
		s.reply("\r\n" + s.answerback)
	}
	s.mu.Lock()
	if s.deliver == nil {
		s.mu.Unlock()
		return io.EOF
	}
	s.text.WriteString(strings.ReplaceAll(text, "\x05", ""))
	if !strings.Contains(s.text.String(), endMark) {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	if s.flush() {
		s.reply(textDelivered)
	} else {
		s.reply(textFailed)
	}
	close(s.done)
	return nil
}

// flush delivers the text one time. It tells if the delivery worked.
func (s *sink) flush() bool {
	s.mu.Lock()
	deliver, text := s.deliver, cleanText(s.text.String())
	s.deliver = nil
	s.mu.Unlock()
	if deliver == nil || text == "" {
		return deliver != nil
	}
	return deliver(text) == nil
}

// backlog is 0: a sink prints at once.
func (*sink) backlog() int { return 0 }

// close delivers the text when NNNN did not.
func (s *sink) close(string) { s.flush() }

// cleanText makes the text of a teleprinter into the text of a
// message: LF line ends, no CR, BEL or NNNN, and no space at the start
// or end.
//
//   - text: the text of the teleprinter.
func cleanText(text string) string {
	if i := strings.Index(text, endMark); i >= 0 {
		text = text[:i]
	}
	text = strings.NewReplacer("\r", "", "\a", "").Replace(text)
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

package bus

import (
	"bufio"
	"fmt"
	"io"
	"sync"
)

// Writer writes messages. It is safe for use by more than one
// goroutine: each message goes out whole.
type Writer struct {
	mu  sync.Mutex
	w   io.Writer
	buf []byte
}

// NewWriter returns a Writer.
//
//   - w: the connection, usually a *net.UnixConn.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w, buf: make([]byte, 0, HeaderSize+512)}
}

// Write encodes one message and writes it in one call to the
// underlying writer.
//
//   - call: the call ID, or 0 for the connection.
//   - m: the message.
func (w *Writer) Write(call uint32, m Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := m.appendBody(w.buf[:HeaderSize])
	if len(b)-HeaderSize > MaxBody {
		return fmt.Errorf("%w: %d bytes", ErrTooLong, len(b)-HeaderSize)
	}
	putHeader(b, Header{Type: m.Type(), Call: call}, len(b)-HeaderSize)
	w.buf = b[:0] // keep a grown buffer for the next message
	_, err := w.w.Write(b)
	return err
}

// Reader reads messages. Only one goroutine may use a Reader.
type Reader struct {
	r    *bufio.Reader
	hdr  [HeaderSize]byte
	body []byte

	// One value for each type, reused by Next, so that a read makes no
	// garbage.
	hello Hello
	open  Open
	audio Audio
	event Event
	close Close
	ping  Ping
	pong  Pong
}

// NewReader returns a Reader.
//
//   - r: the connection.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, 4096), body: make([]byte, 0, 512)}
}

// Next reads the next message. The returned Message is valid only
// until the next call to Next; copy what you must keep.
func (r *Reader) Next() (Header, Message, error) {
	if _, err := io.ReadFull(r.r, r.hdr[:]); err != nil {
		return Header{}, nil, err
	}
	h, n, err := parseHeader(r.hdr[:])
	if err != nil {
		return Header{}, nil, err
	}
	if cap(r.body) < n {
		r.body = make([]byte, n)
	}
	r.body = r.body[:n]
	if _, err := io.ReadFull(r.r, r.body); err != nil {
		return Header{}, nil, err
	}
	m := r.slot(h.Type)
	if m == nil {
		return h, nil, fmt.Errorf("%w: %d", ErrType, h.Type)
	}
	if err := m.parseBody(r.body); err != nil {
		return h, nil, fmt.Errorf("bus: %v body: %w", h.Type, err)
	}
	return h, m, nil
}

// slot returns the reused value for a message type, or nil for an
// unknown type.
func (r *Reader) slot(t Type) Message {
	switch t {
	case TypeHello:
		return &r.hello
	case TypeOpen:
		return &r.open
	case TypeAudio:
		return &r.audio
	case TypeEvent:
		return &r.event
	case TypeClose:
		return &r.close
	case TypePing:
		return &r.ping
	case TypePong:
		return &r.pong
	}
	return nil
}

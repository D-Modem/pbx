package installer

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/D-Modem/pbx/system/console"
)

// The shared wizard: one Session holds the Wizard, and each terminal
// (the console on tty1, and each SSH log-in of the installer user)
// attaches to it through a Unix socket. All the terminals show the same
// screen, and a key of any terminal goes to the wizard. Thus an install
// that starts on the console can continue over SSH, as with the Ubuntu
// installer.
//
// A frame on the socket is one type byte, a 4-byte big-endian length,
// then the data.

// The types of the frames.
const (
	frameKeys   = 'k' // terminal to session: the bytes of the keyboard
	frameSize   = 's' // terminal to session: 2 bytes of columns, 2 of rows
	frameShellD = 'r' // terminal to session: the shell ended
	frameScreen = 'o' // session to terminal: the ANSI bytes of the screen
	frameShell  = 'x' // session to terminal: run a shell
)

// WriteFrame writes one frame.
//
//   - w: the socket.
//   - typ: the type.
//   - data: the data.
func WriteFrame(w io.Writer, typ byte, data []byte) error {
	b := make([]byte, 5, 5+len(data))
	b[0] = typ
	binary.BigEndian.PutUint32(b[1:], uint32(len(data)))
	_, err := w.Write(append(b, data...))
	return err
}

// ReadFrame reads one frame. A frame larger than 4 MiB is an error.
//
//   - r: the socket.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > 4<<20 {
		return 0, nil, errors.New("session: frame too large")
	}
	data := make([]byte, n)
	_, err := io.ReadFull(r, data)
	return h[0], data, err
}

// SizeFrame returns the data of a size frame.
//
//   - w, h: the columns and rows.
func SizeFrame(w, h int) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint16(b, uint16(w))
	binary.BigEndian.PutUint16(b[2:], uint16(h))
	return b
}

// Session is the shared wizard.
type Session struct {
	mu      sync.Mutex
	w       *Wizard
	clients map[*client]bool
	last    *client // the terminal of the last key, for the shell
}

// client is one terminal.
type client struct {
	conn    net.Conn
	w, h    int
	dirty   chan struct{} // a signal to draw the screen again
	shell   chan struct{} // a signal to run a shell
	inShell bool
	done    chan struct{}
}

// NewSession returns the session of a wizard. It sets the Sync and
// Shell functions of the wizard.
//
//   - w: the wizard.
func NewSession(w *Wizard) *Session {
	s := &Session{w: w, clients: map[*client]bool{}}
	w.Sync = func(f func()) {
		s.mu.Lock()
		f()
		s.mu.Unlock()
		s.redraw()
	}
	w.Shell = func() {
		// The lock is held: the key of s.last called this.
		if c := s.last; c != nil {
			c.inShell = true
			select {
			case c.shell <- struct{}{}:
			default:
			}
		}
	}
	return s
}

// Serve accepts terminals on a listener until it closes.
//
//   - l: the Unix socket.
func (s *Session) Serve(l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go s.Handle(conn)
	}
}

// redraw marks all the terminals to draw the screen again.
func (s *Session) redraw() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		select {
		case c.dirty <- struct{}{}:
		default:
		}
	}
}

// Handle serves one terminal until it disconnects.
//
//   - conn: the connection of the terminal.
func (s *Session) Handle(conn net.Conn) {
	c := &client{conn: conn, w: 80, h: 24, dirty: make(chan struct{}, 1), shell: make(chan struct{}, 1), done: make(chan struct{})}
	s.mu.Lock()
	s.clients[c] = true
	s.w.SetTerminals(len(s.clients))
	s.mu.Unlock()
	s.redraw()
	go s.writer(c)
	defer func() {
		close(c.done)
		conn.Close()
		s.mu.Lock()
		delete(s.clients, c)
		if s.last == c {
			s.last = nil
		}
		s.w.SetTerminals(len(s.clients))
		s.mu.Unlock()
		s.redraw()
	}()
	r := bufio.NewReader(conn)
	for {
		typ, data, err := ReadFrame(r)
		if err != nil {
			return
		}
		s.mu.Lock()
		switch typ {
		case frameSize:
			if len(data) == 4 {
				c.w = int(binary.BigEndian.Uint16(data))
				c.h = int(binary.BigEndian.Uint16(data[2:]))
			}
		case frameShellD:
			c.inShell = false
		case frameKeys:
			s.last = c
			for _, e := range console.Decode(data) {
				s.w.Key(e)
			}
		}
		s.mu.Unlock()
		s.redraw()
	}
}

// writer draws the screen for a terminal when it is dirty, and sends
// the shell request.
//
//   - c: the terminal.
func (s *Session) writer(c *client) {
	for {
		select {
		case <-c.done:
			return
		case <-c.shell:
			if WriteFrame(c.conn, frameShell, nil) != nil {
				return
			}
		case <-c.dirty:
			s.mu.Lock()
			if c.inShell {
				s.mu.Unlock()
				continue
			}
			cv := s.Screen(c.w, c.h)
			s.mu.Unlock()
			var b bytesBuffer
			cv.Render(&b)
			if WriteFrame(c.conn, frameScreen, b) != nil {
				return
			}
		}
	}
}

// bytesBuffer is an io.Writer of a byte slice.
type bytesBuffer []byte

func (b *bytesBuffer) Write(p []byte) (int, error) {
	*b = append(*b, p...)
	return len(p), nil
}

// Screen draws the wizard on a canvas of a size. It needs the lock.
//
//   - w, h: the size of the terminal.
func (s *Session) Screen(w, h int) *console.Canvas {
	if w < 80 || h < 24 {
		c := console.NewCanvas(max(w, 1), max(h, 1))
		c.Text(0, 0, "Make the terminal 80x24 or larger.", stBodyB)
		return c
	}
	c := console.NewCanvas(w, h)
	s.w.Draw(c)
	return c
}

// Do runs a function with the lock, for the tests and the commands
// that read the wizard.
//
//   - f: the function.
func (s *Session) Do(f func(w *Wizard)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.w)
}

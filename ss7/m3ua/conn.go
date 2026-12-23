package m3ua

import (
	"errors"
	"net"
	"sync"
	"time"

	"github.com/pion/logging"
	"github.com/pion/sctp"
)

// PPID is the SCTP payload protocol identifier of M3UA.
const PPID = 3

// Conn is an SCTP association that carries M3UA messages. Each message
// is one SCTP message on a stream. Stream 0 carries management
// messages; DATA messages use the other streams.
type Conn interface {
	// Recv reads the next message into buf, and returns its length and
	// its stream.
	Recv(buf []byte) (n int, stream uint16, err error)
	// Send sends one message on a stream.
	Send(stream uint16, b []byte) error
	// Streams returns the number of outbound streams.
	Streams() uint16
	// Close ends the association.
	Close() error
}

// ErrClosed tells that the association is closed.
var ErrClosed = errors.New("m3ua: association closed")

// pionConn is SCTP in user space (pion/sctp) over a packet connection,
// for example SCTP over UDP (RFC 6951). D-PBX uses it where the kernel
// has no SCTP, and in the tests.
type pionConn struct {
	a       *sctp.Association
	streams uint16

	mu   sync.Mutex
	open map[uint16]*sctp.Stream // the streams that this end opened or accepted

	in   chan received
	done chan struct{}
	once sync.Once
}

// received is one message that a stream reader got.
type received struct {
	b      []byte
	stream uint16
	err    error
}

// streamCount is the number of streams that D-PBX uses in each
// direction: 0 for management and 1 to 15 for DATA.
const streamCount = 16

// DialUDP makes an SCTP association over a UDP socket, as a client.
//
//   - pc: the UDP socket, connected to the far end.
func DialUDP(pc net.Conn) (Conn, error) {
	a, err := sctp.Client(sctp.Config{NetConn: pc, LoggerFactory: logging.NewDefaultLoggerFactory()})
	if err != nil {
		return nil, err
	}
	return newPionConn(a), nil
}

// AcceptUDP waits for an SCTP association over a UDP socket, as a
// server.
//
//   - pc: the UDP socket, connected to the far end.
func AcceptUDP(pc net.Conn) (Conn, error) {
	a, err := sctp.Server(sctp.Config{NetConn: pc, LoggerFactory: logging.NewDefaultLoggerFactory()})
	if err != nil {
		return nil, err
	}
	return newPionConn(a), nil
}

// newPionConn starts to accept the streams of the far end.
func newPionConn(a *sctp.Association) *pionConn {
	c := &pionConn{a: a, streams: streamCount, open: make(map[uint16]*sctp.Stream),
		in: make(chan received, 64), done: make(chan struct{})}
	go c.accept()
	return c
}

// accept reads each stream that the far end opens.
func (c *pionConn) accept() {
	for {
		s, err := c.a.AcceptStream()
		if err != nil {
			c.deliver(received{err: ErrClosed})
			return
		}
		c.mu.Lock()
		if _, ok := c.open[s.StreamIdentifier()]; !ok {
			c.open[s.StreamIdentifier()] = s
		}
		c.mu.Unlock()
		go c.read(s)
	}
}

// read gives each message of a stream to Recv.
func (c *pionConn) read(s *sctp.Stream) {
	for {
		buf := make([]byte, MaxLen)
		n, _, err := s.ReadSCTP(buf)
		if err != nil {
			return
		}
		if !c.deliver(received{b: buf[:n], stream: s.StreamIdentifier()}) {
			return
		}
	}
}

// deliver queues a message for Recv, and tells false after Close.
func (c *pionConn) deliver(r received) bool {
	select {
	case c.in <- r:
		return true
	case <-c.done:
		return false
	}
}

// Recv returns the next message of any stream.
func (c *pionConn) Recv(buf []byte) (int, uint16, error) {
	select {
	case r := <-c.in:
		if r.err != nil {
			return 0, 0, r.err
		}
		return copy(buf, r.b), r.stream, nil
	case <-c.done:
		return 0, 0, ErrClosed
	}
}

// Send sends one message, and opens the stream at its first use.
func (c *pionConn) Send(stream uint16, b []byte) error {
	c.mu.Lock()
	s, ok := c.open[stream]
	if !ok {
		var err error
		if s, err = c.a.OpenStream(stream, sctp.PayloadProtocolIdentifier(PPID)); err != nil {
			// The far end opened the stream first: accept gives it.
			c.mu.Unlock()
			if s = c.waitStream(stream); s == nil {
				return err
			}
			c.mu.Lock()
		} else {
			c.open[stream] = s
			go c.read(s)
		}
	}
	c.mu.Unlock()
	_, err := s.WriteSCTP(b, sctp.PayloadProtocolIdentifier(PPID))
	return err
}

// waitStream waits up to one second for accept to get a stream that
// the far end opened, and returns it, or nil.
func (c *pionConn) waitStream(id uint16) *sctp.Stream {
	for range 100 {
		c.mu.Lock()
		s := c.open[id]
		c.mu.Unlock()
		if s != nil {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// Streams returns the number of streams that D-PBX uses.
func (c *pionConn) Streams() uint16 { return c.streams }

// Close ends the association.
func (c *pionConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.a.Close()
}

// PeerConn makes a UDP socket that reads only from one peer and writes
// to it, for SCTP over UDP with a peer at a fixed address.
//
//   - c: the UDP socket, bound to the local address.
//   - peer: the address of the far end.
func PeerConn(c *net.UDPConn, peer *net.UDPAddr) net.Conn {
	return &peerConn{UDPConn: c, peer: peer}
}

// peerConn is a UDP socket that reads from and writes to one peer.
type peerConn struct {
	*net.UDPConn
	peer *net.UDPAddr
}

// Read reads the next datagram of the peer; others are dropped.
func (c *peerConn) Read(b []byte) (int, error) {
	for {
		n, from, err := c.ReadFromUDPAddrPort(b)
		if err != nil || from == c.peer.AddrPort() || from.Addr().Unmap() == c.peer.AddrPort().Addr().Unmap() && from.Port() == c.peer.AddrPort().Port() {
			return n, err
		}
	}
}

// Write sends a datagram to the peer.
func (c *peerConn) Write(b []byte) (int, error) { return c.WriteToUDP(b, c.peer) }

// RemoteAddr returns the peer.
func (c *peerConn) RemoteAddr() net.Addr { return c.peer }

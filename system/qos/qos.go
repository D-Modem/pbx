// Package qos marks IP packets with a DSCP value (RFC 2474), so that
// the routers of a network can give voice packets priority. It sets
// IP_TOS for IPv4 and IPV6_TCLASS for IPv6 on a socket.
package qos

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
)

// The usual DSCP values (RFC 4594).
const (
	BestEffort = 0  // CS0: no priority
	CS3        = 24 // signalling, for example SIP
	AF41       = 34 // interactive video
	EF         = 46 // Expedited Forwarding: voice
)

// Check returns an error if a DSCP value is not 0 to 63.
//
//   - name: the name of the setting, for the error.
//   - v: the value.
func Check(name string, v int) error {
	if v < 0 || v > 63 {
		return fmt.Errorf("%s: the DSCP value %d is not 0 to 63", name, v)
	}
	return nil
}

// Set marks the packets that a socket sends with a DSCP value. It
// sets the IPv4 and the IPv6 field, because a dual-stack socket can
// send both. It fails only if neither can be set.
//
//   - rc: the raw socket, from SyscallConn.
//   - dscp: 0 to 63.
func Set(rc syscall.RawConn, dscp int) error {
	var err error
	cerr := rc.Control(func(fd uintptr) { err = setTOS(fd, dscp<<2) })
	return errors.Join(cerr, err)
}

// SetConn is Set for a connection that gives its raw socket, for
// example *net.UDPConn or *net.TCPConn. A connection with no raw
// socket is not changed.
//
//   - c: the connection.
//   - dscp: 0 to 63.
func SetConn(c any, dscp int) error {
	sc, ok := c.(syscall.Conn)
	if !ok {
		return nil
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return err
	}
	return Set(rc, dscp)
}

// Control returns a net.Dialer Control function that marks each new
// connection with the value of mark for its address.
//
//   - mark: the DSCP value for a remote address ("host:port").
func Control(mark func(addr string) int) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, c syscall.RawConn) error {
		return Set(c, mark(address))
	}
}

// PacketConn is a UDP socket that marks each packet with the DSCP
// value of its remote address. It changes the socket option only when
// the value changes. A lock keeps the option and the packet together,
// so the writes of a PacketConn do not run at the same time.
type PacketConn struct {
	net.PacketConn
	raw  syscall.RawConn
	mark func(addr net.Addr) int

	mu  sync.Mutex
	cur int // the value on the socket; -1 before the first write
}

// NewPacketConn wraps a UDP socket.
//
//   - c: the socket; it must give its raw socket (*net.UDPConn does).
//   - mark: the DSCP value for a remote address.
func NewPacketConn(c net.PacketConn, mark func(addr net.Addr) int) (*PacketConn, error) {
	sc, ok := c.(syscall.Conn)
	if !ok {
		return nil, errors.New("qos: the socket has no raw socket")
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return nil, err
	}
	return &PacketConn{PacketConn: c, raw: raw, mark: mark, cur: -1}, nil
}

// WriteTo marks the socket for addr, then sends the packet. If the
// mark cannot be set, the packet goes with the value before.
func (c *PacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	d := c.mark(addr)
	c.mu.Lock()
	defer c.mu.Unlock()
	if d != c.cur && Set(c.raw, d) == nil {
		c.cur = d
	}
	return c.PacketConn.WriteTo(b, addr)
}

// Listener marks each connection that it accepts.
type Listener struct {
	net.Listener
	DSCP int
}

// Accept accepts a connection and marks it. A mark that fails does not
// stop the connection.
func (l Listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		SetConn(c, l.DSCP)
	}
	return c, err
}

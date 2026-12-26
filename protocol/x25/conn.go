package x25

import (
	"bufio"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// XOTPort is the TCP port of XOT (RFC 1613).
const XOTPort = 1998

// xotHeaderLen is the length of the XOT header: the version (2 octets,
// 0) and the length of the packet (2 octets).
const xotHeaderLen = 4

// maxPacket is the longest packet that the reader takes: a data packet
// of 4096 octets and its header.
const maxPacket = 4096 + 3

// writePacket sends one packet in an XOT frame.
//
//   - w: the TCP connection.
//   - p: the packet.
func writePacket(w io.Writer, p packet) error {
	if len(p.body) > maxPacket-3 {
		return fmt.Errorf("x25: packet of %d octets is too long", len(p.body)+3)
	}
	b := p.encode()
	var h [xotHeaderLen]byte
	binary.BigEndian.PutUint16(h[2:], uint16(len(b)))
	_, err := w.Write(append(h[:], b...))
	return err
}

// readPacket reads one XOT frame and decodes its packet.
//
//   - r: the TCP connection.
func readPacket(r io.Reader) (packet, error) {
	var h [xotHeaderLen]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return packet{}, err
	}
	if v := binary.BigEndian.Uint16(h[:2]); v != 0 {
		return packet{}, fmt.Errorf("%w: XOT version %d", ErrFormat, v)
	}
	n := int(binary.BigEndian.Uint16(h[2:]))
	if n > maxPacket {
		return packet{}, fmt.Errorf("%w: XOT length %d", ErrFormat, n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return packet{}, err
	}
	return decode(b)
}

// Message is one complete message of a virtual call: the data of a
// sequence of data packets with the M bit, up to the last.
type Message struct {
	Q    bool // the qualifier bit: an X.29 control message for a PAD
	Data []byte
}

// Conn is one virtual call over XOT. Its methods are safe for use from
// many goroutines, but only one goroutine reads.
type Conn struct {
	nc     net.Conn
	r      *bufio.Reader
	lcn    uint16
	size   int // the packet size of the call
	window int // the window of the call

	wmu sync.Mutex // one packet at a time on the socket

	mu     sync.Mutex
	cond   *sync.Cond // signals a change of the send window or the end
	ps     byte       // the P(S) of the next data packet to send
	peerPR byte       // the last P(R) from the far end: the lower edge of the window
	ready  bool       // false after RNR
	pr     byte       // the P(S) that the next data packet from the far end must have
	err    error      // the end of the call; nil while it runs

	in      chan Message
	partial []byte // the data of the packets with the M bit, before the last
	partQ   bool
	done    chan struct{}
	confirm chan struct{} // closed by a clear confirm
}

// Dial makes a virtual call to an XOT host.
//
//   - ctx: ends the connection and the wait for the answer.
//   - addr: the host and port of the XOT host; the port defaults to
//     1998.
//   - req: the call request. The answer sets the packet size and the
//     window of the call.
func Dial(ctx context.Context, addr string, req CallRequest) (*Conn, error) {
	if !req.Called.Valid() || !req.Calling.Valid() {
		return nil, fmt.Errorf("x25: address %q or %q is not X.121", req.Called, req.Calling)
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, fmt.Sprint(XOTPort))
	}
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c := newConn(nc, bufio.NewReader(nc), 1, req)
	stop := context.AfterFunc(ctx, func() { nc.Close() })
	defer stop()
	if err := writePacket(nc, packet{lcn: c.lcn, typ: typeCallRequest, body: req.encode()}); err != nil {
		nc.Close()
		return nil, err
	}
	for {
		p, err := readPacket(c.r)
		if err != nil {
			nc.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		switch p.typ {
		case typeCallAccepted:
			// The answer can lower the packet size and the window.
			if _, _, rest, err := parseAddresses(p.body); err == nil && len(rest) > 0 && len(rest) >= 1+int(rest[0]) {
				c.size, c.window = parseFacilities(rest[1:1+int(rest[0])], c.size, c.window)
			}
			go c.readLoop()
			return c, nil
		case typeClearRequest:
			writePacket(nc, packet{lcn: c.lcn, typ: typeClearConfirm})
			nc.Close()
			return nil, clearError(p.body)
		}
	}
}

// newConn returns the state of a call before its first data packet.
//
//   - nc, r: the TCP connection and its reader.
//   - lcn: the logical channel of the call.
//   - req: the call request; its packet size and window, or the
//     defaults.
func newConn(nc net.Conn, r *bufio.Reader, lcn uint16, req CallRequest) *Conn {
	c := &Conn{nc: nc, r: r, lcn: lcn, size: cmp.Or(req.PacketSize, DefaultPacketSize), window: cmp.Or(req.Window, DefaultWindow),
		ready: true, in: make(chan Message, 16), done: make(chan struct{}), confirm: make(chan struct{})}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// clearError returns the ClearError of the body of a clear or restart
// indication.
func clearError(b []byte) *ClearError {
	e := &ClearError{}
	if len(b) > 0 {
		e.Cause = b[0]
	}
	if len(b) > 1 {
		e.Diagnostic = b[1]
	}
	return e
}

// PacketSize returns the packet size of the call.
func (c *Conn) PacketSize() int { return c.size }

// Window returns the window of the call.
func (c *Conn) Window() int { return c.window }

// send writes one packet of the call.
func (c *Conn) send(typ byte, body []byte, q bool) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return writePacket(c.nc, packet{q: q, lcn: c.lcn, typ: typ, body: body})
}

// end records the end of the call, once, and wakes the writers and the
// reader.
func (c *Conn) end(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
		close(c.done)
	}
	c.cond.Broadcast()
	c.mu.Unlock()
}

// readLoop reads the packets of the far end until the call ends.
func (c *Conn) readLoop() {
	defer close(c.in)
	defer c.nc.Close()
	for {
		p, err := readPacket(c.r)
		if err != nil {
			c.end(fmt.Errorf("x25: %w", err))
			return
		}
		if !c.handle(p) {
			return
		}
	}
}

// handle acts on one packet. It returns false when the call ended.
func (c *Conn) handle(p packet) bool {
	if p.isData() {
		pr, more, ps := p.dataFields()
		c.mu.Lock()
		if ps != c.pr {
			c.mu.Unlock()
			// An out of sequence packet: reset the call (X.25 5.4.4).
			c.reset(0x05, 0x01)
			return true
		}
		c.pr = (c.pr + 1) % 8
		c.peerPR = pr
		next := c.pr
		c.cond.Broadcast()
		c.mu.Unlock()
		c.partial = append(c.partial, p.body...)
		c.partQ = c.partQ || p.q
		if !more {
			m := Message{Q: c.partQ, Data: c.partial}
			c.partial, c.partQ = nil, false
			select {
			case c.in <- m:
			case <-c.done:
				return false
			}
		}
		// Acknowledge at once: the reader keeps up with the far end.
		c.send(typeRR|next<<5, nil, false)
		return true
	}
	if pr, ready, ok := p.flow(); ok {
		c.mu.Lock()
		c.peerPR, c.ready = pr, ready
		c.cond.Broadcast()
		c.mu.Unlock()
		return true
	}
	switch p.typ {
	case typeClearRequest:
		c.send(typeClearConfirm, nil, false)
		c.end(clearError(p.body))
		return false
	case typeClearConfirm:
		close(c.confirm)
		c.end(&ClearError{})
		return false
	case typeRestartReq:
		c.send(typeRestartConf, nil, false)
		c.end(clearError(p.body))
		return false
	case typeResetRequest:
		c.send(typeResetConfirm, nil, false)
		c.resetState()
	case typeInterrupt:
		c.send(typeInterruptConf, nil, false)
	}
	return true
}

// reset sends a reset request and starts the call again from P(S) 0.
func (c *Conn) reset(cause, diag byte) {
	c.send(typeResetRequest, []byte{cause, diag}, false)
	c.resetState()
}

// resetState sets the sequence numbers to 0 (X.25 section 4.4.3) and
// drops a message with the M bit that did not end.
func (c *Conn) resetState() {
	c.mu.Lock()
	c.ps, c.peerPR, c.pr, c.ready = 0, 0, 0, true
	c.cond.Broadcast()
	c.mu.Unlock()
	c.partial, c.partQ = nil, false
}

// ReadMessage returns the next complete message from the far end. It
// returns the reason when the call ended: a *ClearError for a clear by
// the far end.
func (c *Conn) ReadMessage() (Message, error) {
	m, ok := <-c.in
	if !ok {
		c.mu.Lock()
		defer c.mu.Unlock()
		return Message{}, c.err
	}
	return m, nil
}

// Write sends data as one message: data packets of the packet size of
// the call, with the M bit on all but the last. It waits while the send
// window is full.
func (c *Conn) Write(b []byte) (int, error) { return c.write(b, false) }

// WriteQ sends one message with the Q bit, for example an X.29 message
// of a PAD.
func (c *Conn) WriteQ(b []byte) (int, error) { return c.write(b, true) }

// write sends a message with or without the Q bit.
func (c *Conn) write(b []byte, q bool) (int, error) {
	sent := 0
	for {
		n := min(len(b)-sent, c.size)
		more := sent+n < len(b)
		c.mu.Lock()
		for c.err == nil && (!c.ready || (c.ps-c.peerPR+8)%8 >= byte(c.window)) {
			c.cond.Wait()
		}
		if c.err != nil {
			err := c.err
			c.mu.Unlock()
			return sent, err
		}
		ps, pr := c.ps, c.pr
		c.ps = (c.ps + 1) % 8
		c.mu.Unlock()
		if err := c.send(dataType(pr, more, ps), b[sent:sent+n], q); err != nil {
			c.end(err)
			return sent, err
		}
		sent += n
		if !more {
			return sent, nil
		}
	}
}

// clearWait is the longest wait for the clear confirm of the far end.
const clearWait = 5 * time.Second

// Clear ends the call with a clear request, and waits a short time for
// the clear confirm.
//
//   - cause: the clearing cause; 0 for "DTE originated".
//   - diag: the diagnostic code.
func (c *Conn) Clear(cause, diag byte) error {
	select {
	case <-c.done:
		return c.nc.Close()
	default:
	}
	err := c.send(typeClearRequest, []byte{cause, diag}, false)
	select {
	case <-c.confirm:
	case <-c.done:
	case <-time.After(clearWait):
	}
	c.end(errors.New("x25: call cleared by the local DTE"))
	c.nc.Close()
	return err
}

// Done returns a channel that closes when the call ends.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Close clears the call.
func (c *Conn) Close() error { return c.Clear(0, 0) }

// Answer takes the incoming call of a new XOT connection. It reads the
// call, asks decide, and then accepts the call or clears it.
//
//   - nc: the TCP connection from the X.25 network.
//   - decide: returns 0 to accept the call, or the clearing cause.
func Answer(nc net.Conn, decide func(CallRequest) (cause byte)) (*Conn, CallRequest, error) {
	r := bufio.NewReader(nc)
	p, err := readPacket(r)
	if err != nil {
		nc.Close()
		return nil, CallRequest{}, err
	}
	if p.typ != typeCallRequest {
		nc.Close()
		return nil, CallRequest{}, fmt.Errorf("%w: type 0x%02x, want an incoming call", ErrFormat, p.typ)
	}
	req, err := parseCallRequest(p.body)
	if err != nil {
		writePacket(nc, packet{lcn: p.lcn, typ: typeClearRequest, body: []byte{0x11, 0}}) // remote procedure error
		nc.Close()
		return nil, CallRequest{}, err
	}
	if cause := decide(req); cause != 0 {
		writePacket(nc, packet{lcn: p.lcn, typ: typeClearRequest, body: []byte{cause, 0}})
		nc.Close()
		return nil, req, &ClearError{Cause: cause}
	}
	c := newConn(nc, r, p.lcn, req)
	// The call accepted packet: no addresses and no facilities, so the
	// call keeps the values of the request.
	if err := c.send(typeCallAccepted, nil, false); err != nil {
		nc.Close()
		return nil, req, err
	}
	go c.readLoop()
	return c, req, nil
}

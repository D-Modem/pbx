package mgcp

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Handler answers a command from a gateway. It runs in a new goroutine
// for each command. It returns the response; the Conn sets its TxID.
type Handler func(m *Message, from netip.AddrPort) *Message

// Conn is the UDP socket of a call agent. It sends commands and sends
// them again until a response comes (RFC 3435 section 3.5), and it
// answers a command that comes again with the same response.
type Conn struct {
	pc *net.UDPConn

	mu      sync.Mutex
	next    uint32
	pending map[uint32]chan *Message // the commands that wait for a response
	seen    map[seenKey]*seenTx      // the commands from the gateways
}

// seenKey is a command from a gateway.
type seenKey struct {
	from netip.AddrPort
	tx   uint32
}

// seenTx is the state of a command from a gateway: its response when
// it is done.
type seenTx struct {
	at   time.Time
	resp []byte // nil while the handler runs
}

// The times of the retransmission.
const (
	firstRetry = 200 * time.Millisecond
	maxRetry   = 4 * time.Second
	giveUp     = 10 * time.Second
	keepSeen   = 30 * time.Second // RFC 3435: at least the longest retransmission time
)

// ErrTimeout tells that a gateway did not answer a command.
var ErrTimeout = errors.New("mgcp: no response")

// Listen opens the UDP socket.
//
//   - addr: the local address, for example "0.0.0.0:2727".
func Listen(addr string) (*Conn, error) {
	ua, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	pc, err := net.ListenUDP("udp", ua)
	if err != nil {
		return nil, err
	}
	return &Conn{pc: pc, next: 1, pending: map[uint32]chan *Message{}, seen: map[seenKey]*seenTx{}}, nil
}

// LocalAddr returns the address of the socket.
func (c *Conn) LocalAddr() netip.AddrPort {
	ap := c.pc.LocalAddr().(*net.UDPAddr).AddrPort()
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

// Serve reads the socket until ctx ends or the socket closes. It gives
// the responses to Send, and the commands to h.
func (c *Conn) Serve(ctx context.Context, h Handler) error {
	stop := context.AfterFunc(ctx, func() { c.pc.Close() })
	defer stop()
	prune := time.NewTicker(keepSeen)
	defer prune.Stop()
	buf := make([]byte, 8192)
	for {
		n, from, err := c.pc.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		select {
		case <-prune.C:
			c.prune()
		default:
		}
		m, err := Parse(buf[:n])
		if err != nil {
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if m.Response() {
			c.deliver(m)
			continue
		}
		c.command(m, from, h)
	}
}

// deliver gives a response to the Send that waits for it.
func (c *Conn) deliver(m *Message) {
	c.mu.Lock()
	ch := c.pending[m.TxID]
	c.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- m:
	default:
	}
}

// command runs the handler for a new command, or sends the response
// again for a command that came again.
func (c *Conn) command(m *Message, from netip.AddrPort, h Handler) {
	k := seenKey{from, m.TxID}
	c.mu.Lock()
	if s := c.seen[k]; s != nil {
		resp := s.resp
		c.mu.Unlock()
		if resp != nil {
			c.pc.WriteToUDPAddrPort(resp, from)
		}
		return
	}
	c.seen[k] = &seenTx{at: time.Now()}
	c.mu.Unlock()
	go func() {
		r := h(m, from)
		if r == nil {
			r = &Message{Code: CodeOK}
		}
		r.Verb, r.TxID = "", m.TxID
		b := r.Append(nil)
		c.mu.Lock()
		if s := c.seen[k]; s != nil {
			s.resp = b
		}
		c.mu.Unlock()
		c.pc.WriteToUDPAddrPort(b, from)
	}()
}

// prune forgets the old commands of the gateways.
func (c *Conn) prune() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, s := range c.seen {
		if time.Since(s.at) > keepSeen {
			delete(c.seen, k)
		}
	}
}

// Send sends a command and returns its final response. It sends the
// command again after 200 ms, 400 ms and so on, until a response comes
// or 10 seconds pass. A provisional response (1xx) stops the
// retransmission; Send then waits for the final response.
//
//   - m: the command; Send sets its TxID.
//   - to: the address of the gateway.
func (c *Conn) Send(ctx context.Context, m *Message, to netip.AddrPort) (*Message, error) {
	ch := make(chan *Message, 4)
	c.mu.Lock()
	for c.pending[c.next] != nil || c.next == 0 {
		c.next = c.next%999999999 + 1
	}
	m.TxID = c.next
	c.next = c.next%999999999 + 1
	c.pending[m.TxID] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, m.TxID)
		c.mu.Unlock()
	}()
	b := m.Append(nil)
	if _, err := c.pc.WriteToUDPAddrPort(b, to); err != nil {
		return nil, err
	}
	retry := firstRetry
	t := time.NewTimer(retry)
	defer t.Stop()
	end := time.After(giveUp)
	provisional := false
	for {
		select {
		case r := <-ch:
			if r.Code < 200 {
				provisional = true
				continue
			}
			return r, nil
		case <-t.C:
			if !provisional {
				c.pc.WriteToUDPAddrPort(b, to)
			}
			retry = min(2*retry, maxRetry)
			t.Reset(retry)
		case <-end:
			return nil, ErrTimeout
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Close closes the socket.
func (c *Conn) Close() error { return c.pc.Close() }

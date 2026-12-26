package telex

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media/baudot"
	"github.com/D-Modem/pbx/protocol/itelex"
)

// The timing of an i-Telex connection.
const (
	charTime   = 150 * time.Millisecond // one character at 50 baud
	burst      = 16                     // the characters that D-PBX sends before it waits
	window     = 16                     // the most characters not printed by the peer
	ackFresh   = 3 * time.Second        // after this time with no acknowledgement, D-PBX sends at the speed of a teleprinter
	ackPeriod  = 500 * time.Millisecond // the time between two acknowledgements
	heartbeat  = 10 * time.Second       // the time with no packet after which D-PBX sends a heartbeat
	setupLimit = 30 * time.Second       // the time for the first packets of a connection
)

// peer is an i-Telex connection: Baudot packets, or plain ASCII text
// for a peer of the ASCII type.
type peer struct {
	conn  net.Conn
	r     *bufio.Reader
	ascii bool
	name  string // the name in the Version packet

	wmu         sync.Mutex // one packet at a time
	versionSent bool
	lastTx      time.Time

	// The write side (one goroutine).
	txSet  int
	sent   int // the codes sent, for the acknowledgements of the peer
	tokens float64
	refill time.Time

	// The read side (one goroutine).
	rxSet    int
	received atomic.Int64 // the codes received
	acked    atomic.Int32 // the last acknowledgement of the peer; -1 for none
	ackAt    atomic.Int64 // the time (UnixNano) of the last acknowledgement

	closeOnce sync.Once
}

// newPeer makes an i-Telex party on a connection.
//
//   - conn: the TCP connection.
//   - r: reads conn; it can hold octets that the caller read before.
//   - ascii: the peer sends plain ASCII text.
//   - name: the name of D-PBX in the Version packet.
func newPeer(conn net.Conn, r *bufio.Reader, ascii bool, name string) *peer {
	p := &peer{conn: conn, r: r, ascii: ascii, name: name, tokens: burst, refill: time.Now()}
	p.acked.Store(-1)
	return p
}

// send writes one packet.
//
//   - pk: the packet.
func (p *peer) send(pk itelex.Packet) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if pk.Type == itelex.Version {
		p.versionSent = true
	}
	p.lastTx = time.Now()
	p.conn.SetWriteDeadline(time.Now().Add(setupLimit))
	_, err := p.conn.Write(itelex.Append(nil, pk))
	return err
}

// hello sends the Version packet, one time.
func (p *peer) hello() error {
	p.wmu.Lock()
	sent := p.versionSent
	p.wmu.Unlock()
	if sent || p.ascii {
		return nil
	}
	return p.send(itelex.VersionPacket(p.name))
}

// next reads the next packet and handles the packets that carry no
// text. It returns a BaudotData, DirectDial, End or Reject packet.
func (p *peer) next() (itelex.Packet, error) {
	for {
		pk, err := itelex.Read(p.r)
		if err != nil {
			return pk, err
		}
		switch pk.Type {
		case itelex.BaudotData, itelex.DirectDial, itelex.End, itelex.Reject:
			return pk, nil
		case itelex.Acknowledge:
			if len(pk.Data) > 0 {
				p.acked.Store(int32(pk.Data[0]))
				p.ackAt.Store(time.Now().UnixNano())
			}
		case itelex.Version:
			if err := p.hello(); err != nil {
				return pk, err
			}
		}
		// A heartbeat and the other types carry nothing for D-PBX.
	}
}

// read returns the text of the peer.
//
//   - ctx: not used: close ends the wait.
func (p *peer) read(context.Context) (string, error) {
	p.conn.SetReadDeadline(time.Time{})
	if p.ascii {
		buf := make([]byte, 256)
		n, err := p.r.Read(buf)
		if err != nil {
			return "", io.EOF
		}
		return strings.ToUpper(string(buf[:n])), nil
	}
	for {
		pk, err := p.next()
		if err != nil {
			return "", io.EOF
		}
		switch pk.Type {
		case itelex.End:
			return "", io.EOF
		case itelex.Reject:
			return "", &rejectError{reason: strings.TrimRight(string(pk.Data), "\x00")}
		case itelex.BaudotData:
			p.received.Add(int64(len(pk.Data)))
			var text string
			text, p.rxSet = baudot.ITA2.Text(itelex.Flip(pk.Data), p.rxSet)
			if text != "" {
				return text, nil
			}
		}
	}
}

// write sends text at the speed of a teleprinter, and waits for the
// acknowledgements of the peer when it sends them.
//
//   - ctx: ends the wait.
//   - text: the text.
func (p *peer) write(ctx context.Context, text string) error {
	if p.ascii {
		p.wmu.Lock()
		defer p.wmu.Unlock()
		_, err := p.conn.Write([]byte(strings.ReplaceAll(text, "\x05", "")))
		return err
	}
	var codes []byte
	codes, p.txSet = baudot.ITA2.Code(text, p.txSet)
	itelex.Flip(codes)
	for len(codes) > 0 {
		n := p.allowance(len(codes))
		if n == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(charTime / 4):
			}
			continue
		}
		if err := p.send(itelex.Packet{Type: itelex.BaudotData, Data: codes[:n]}); err != nil {
			return err
		}
		p.sent += n
		p.tokens -= float64(n)
		codes = codes[n:]
	}
	return nil
}

// allowance gives the number of codes that write can send now: the
// speed of a teleprinter, and the window of the acknowledgements when
// they are recent.
//
//   - want: the codes that wait.
func (p *peer) allowance(want int) int {
	now := time.Now()
	p.tokens = min(burst, p.tokens+float64(now.Sub(p.refill))/float64(charTime))
	p.refill = now
	n := min(want, int(p.tokens), itelex.MaxData)
	if a := p.acked.Load(); a >= 0 && now.Sub(time.Unix(0, p.ackAt.Load())) < ackFresh {
		unprinted := (p.sent - int(a)) & 0xff
		n = min(n, window-unprinted)
	}
	return max(n, 0)
}

// backlog is 0: the peer acknowledges its own printing.
func (*peer) backlog() int { return 0 }

// start sends the acknowledgements and the heartbeats.
//
//   - ctx: the connection.
//   - printed: gives the backlog of the party that prints the text of
//     the peer.
func (p *peer) start(ctx context.Context, printed func() int) {
	if p.ascii {
		return
	}
	go func() {
		tick := time.NewTicker(ackPeriod)
		defer tick.Stop()
		last := -1
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			ack := int(p.received.Load()-int64(printed())) & 0xff
			p.wmu.Lock()
			idle := time.Since(p.lastTx) >= heartbeat
			p.wmu.Unlock()
			var err error
			switch {
			case ack != last:
				err = p.send(itelex.Packet{Type: itelex.Acknowledge, Data: []byte{byte(ack)}})
				last = ack
			case idle:
				err = p.send(itelex.Packet{Type: itelex.Heartbeat})
			}
			if err != nil {
				return
			}
		}
	}()
}

// close sends End, or Reject with a reason, and closes the connection.
//
//   - reason: empty for End.
func (p *peer) close(reason string) {
	p.closeOnce.Do(func() {
		if !p.ascii {
			pk := itelex.Packet{Type: itelex.End}
			if reason != "" {
				pk = itelex.Packet{Type: itelex.Reject, Data: []byte(reason)}
			}
			p.send(pk)
		}
		p.conn.Close()
	})
}

// errDirectDial tells that the first packets of a peer are not valid.
var errDirectDial = errors.New("telex: no direct dial from the peer")

// accept reads the first packets of an incoming connection, up to the
// direct dial or the first text.
//
//   - conn: the connection.
//   - name: the name of D-PBX.
//
// It returns the peer, the extension that the peer dialed ("" for
// none), and the text that came before the extension.
func accept(conn net.Conn, name string) (*peer, string, string, error) {
	r := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(setupLimit))
	first, err := r.Peek(1)
	if err != nil {
		return nil, "", "", err
	}
	if first[0] > 0x1f && first[0] < 0x80 {
		return newPeer(conn, r, true, name), "", "", nil
	}
	p := newPeer(conn, r, false, name)
	pk, err := p.next()
	if err != nil {
		return nil, "", "", err
	}
	switch pk.Type {
	case itelex.DirectDial:
		if len(pk.Data) == 0 {
			return nil, "", "", errDirectDial
		}
		return p, itelex.DecodeExtension(pk.Data[0]), "", nil
	case itelex.BaudotData:
		p.received.Add(int64(len(pk.Data)))
		var text string
		text, p.rxSet = baudot.ITA2.Text(itelex.Flip(pk.Data), p.rxSet)
		return p, "", text, nil
	}
	return nil, "", "", errDirectDial
}

// connect makes an outgoing i-Telex connection, and sends the Version
// and the direct dial.
//
//   - ctx: ends the connection setup.
//   - to: the entry of the number.
//   - name: the name of D-PBX.
func connect(ctx context.Context, to itelex.Peer, name string) (*peer, error) {
	d := net.Dialer{Timeout: setupLimit}
	conn, err := d.DialContext(ctx, "tcp", to.Target())
	if err != nil {
		return nil, err
	}
	p := newPeer(conn, bufio.NewReader(conn), !to.Baudot(), name)
	if p.ascii {
		return p, nil
	}
	ext, err := itelex.EncodeExtension(to.Extension)
	if err == nil {
		err = p.hello()
	}
	if err == nil {
		err = p.send(itelex.Packet{Type: itelex.DirectDial, Data: []byte{ext}})
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return p, nil
}

// Package m2pa is the MTP2 peer-to-peer adaptation layer (RFC 4165): an
// SS7 signalling link between two signalling points over SCTP. MTP3
// sends its messages on the link as it does on an MTP2 link of an E1
// or T1 line.
package m2pa

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
	"github.com/D-Modem/pbx/protocol/ss7/mtp3"
	"github.com/D-Modem/pbx/protocol/ss7/sctp"
)

// PPID is the SCTP payload protocol identifier of M2PA.
const PPID = 5

// Port is the SCTP port of M2PA.
const Port = 3565

// The message header: the common header of SIGTRAN, then the BSN and
// the FSN.
const (
	version    = 1
	class      = 11 // M2PA
	typeData   = 1  // User Data
	typeStatus = 2  // Link Status
	headerLen  = 16
	seqMask    = 1<<24 - 1
)

// Status is a link status (RFC 4165 3.3.2).
type Status uint32

// The link statuses.
const (
	StatusAlignment     Status = 1
	StatusProvingNormal Status = 2
	StatusProvingEmerg  Status = 3
	StatusReady         Status = 4
	StatusProcOutage    Status = 5
	StatusProcRecovered Status = 6
	StatusBusy          Status = 7
	StatusBusyEnded     Status = 8
	StatusOutOfService  Status = 9
)

// The streams of the messages.
const (
	streamStatus uint16 = 0 // link status messages
	streamData   uint16 = 1 // user data
)

// The errors of a link.
var (
	ErrFormat     = errors.New("m2pa: bad message")
	ErrNotReady   = errors.New("m2pa: link not in service")
	ErrOutOfServ  = errors.New("m2pa: the far end took the link out of service")
	ErrAlignTimer = errors.New("m2pa: alignment timed out")
)

// Config is the configuration of a link.
type Config struct {
	Format mtp3.Format // the point code format of the routing labels
	// Proving is the proving period after alignment; default 2 s.
	Proving time.Duration
	// Align is the longest time to bring the link into service;
	// default 30 s.
	Align time.Duration
	Log   *slog.Logger
}

// Link is one M2PA signalling link (mtp3.Link).
type Link struct {
	conn sctp.Conn
	cfg  Config
	data func(d m3ua.ProtocolData)

	mu       sync.Mutex
	inServ   bool
	fsn, bsn uint32 // the last FSN sent and the last FSN received
	peer     Status // the last status from the far end

	status chan Status
	done   chan struct{}
	once   sync.Once
	err    error
}

// Start aligns the link and returns when it is in service. Then each
// user data message goes to data, which must not keep d.Data.
func Start(ctx context.Context, conn sctp.Conn, cfg Config, data func(d m3ua.ProtocolData)) (*Link, error) {
	if cfg.Proving == 0 {
		cfg.Proving = 2 * time.Second
	}
	if cfg.Align == 0 {
		cfg.Align = 30 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	l := &Link{conn: conn, cfg: cfg, data: data, fsn: seqMask, bsn: seqMask,
		status: make(chan Status, 16), done: make(chan struct{})}
	go l.read()
	if err := l.align(ctx); err != nil {
		l.stop(err)
		conn.Close()
		return nil, err
	}
	return l, nil
}

// align runs the alignment and the proving (RFC 4165 4.1.3): send
// Alignment until the far end aligns, then Proving for the proving
// period, then Ready. The link is in service when both ends are ready.
func (l *Link) align(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, l.cfg.Align)
	defer cancel()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	send := StatusAlignment
	var proving <-chan time.Time
	peerReady := false
	l.sendStatus(send)
	for {
		select {
		case <-ctx.Done():
			return ErrAlignTimer
		case <-l.done:
			return l.err
		case <-tick.C:
			if send != StatusReady {
				l.sendStatus(send)
			}
		case <-proving:
			send = StatusReady
			l.sendStatus(send)
			if peerReady {
				return l.inService()
			}
		case st := <-l.status:
			switch st {
			case StatusAlignment, StatusProvingNormal, StatusProvingEmerg:
				if send == StatusAlignment {
					send = StatusProvingNormal
					l.sendStatus(send)
					proving = time.After(l.cfg.Proving)
				}
			case StatusReady:
				peerReady = true
				if send == StatusReady {
					return l.inService()
				}
			case StatusOutOfService:
				if send == StatusReady || send == StatusProvingNormal {
					// The far end started again: align again.
					send, proving, peerReady = StatusAlignment, nil, false
				}
			}
		}
	}
}

// inService puts the link in service.
func (l *Link) inService() error {
	l.mu.Lock()
	l.inServ = true
	l.mu.Unlock()
	l.cfg.Log.Info("m2pa: link in service")
	return nil
}

// read reads the messages until the association ends.
func (l *Link) read() {
	buf := make([]byte, sctp.MaxLen)
	for {
		n, _, err := l.conn.Recv(buf)
		if err != nil {
			l.stop(err)
			return
		}
		if err := l.handle(buf[:n]); err != nil {
			l.cfg.Log.Info("m2pa: message dropped", "err", err)
		}
	}
}

// handle processes one message.
func (l *Link) handle(b []byte) error {
	if len(b) < headerLen || b[0] != version || b[2] != class || int(binary.BigEndian.Uint32(b[4:])) != len(b) {
		return ErrFormat
	}
	bsn, fsn := binary.BigEndian.Uint32(b[8:])&seqMask, binary.BigEndian.Uint32(b[12:])&seqMask
	_ = bsn // SCTP is reliable: D-PBX does not resend on BSN
	body := b[headerLen:]
	switch b[3] {
	case typeStatus:
		if len(body) < 4 {
			return ErrFormat
		}
		st := Status(binary.BigEndian.Uint32(body))
		l.mu.Lock()
		l.peer = st
		up := l.inServ
		l.mu.Unlock()
		if up && st == StatusOutOfService {
			l.stop(ErrOutOfServ)
			l.conn.Close()
			return nil
		}
		select {
		case l.status <- st:
		default:
		}
	case typeData:
		// The priority octet, then the MTP3 message.
		if len(body) < 1 {
			return ErrFormat
		}
		l.mu.Lock()
		l.bsn = fsn
		up := l.inServ
		l.mu.Unlock()
		if !up {
			// User data while Ready: the far end is in service.
			select {
			case l.status <- StatusReady:
			default:
			}
			return nil
		}
		d, err := l.cfg.Format.ParseMSU(body[1:])
		if err != nil {
			return err
		}
		l.data(d)
	default:
		return fmt.Errorf("%w: type %d", ErrFormat, b[3])
	}
	return nil
}

// header adds the header of a message with the sequence numbers. The
// lock is held.
func (l *Link) header(b []byte, typ byte, length int) []byte {
	b = append(b, version, 0, class, typ)
	b = binary.BigEndian.AppendUint32(b, uint32(length))
	b = binary.BigEndian.AppendUint32(b, l.bsn)
	return binary.BigEndian.AppendUint32(b, l.fsn)
}

// sendStatus sends a link status message.
func (l *Link) sendStatus(st Status) error {
	l.mu.Lock()
	b := l.header(make([]byte, 0, headerLen+4), typeStatus, headerLen+4)
	l.mu.Unlock()
	return l.conn.Send(streamStatus, binary.BigEndian.AppendUint32(b, uint32(st)))
}

// Send sends an MTP3 message on the link.
func (l *Link) Send(d m3ua.ProtocolData) error {
	l.mu.Lock()
	if !l.inServ {
		l.mu.Unlock()
		return ErrNotReady
	}
	l.fsn = (l.fsn + 1) & seqMask
	b := l.header(make([]byte, 0, headerLen+1+8+len(d.Data)), typeData, 0)
	l.mu.Unlock()
	b = append(b, 0) // the priority octet
	b = l.cfg.Format.AppendMSU(b, d)
	binary.BigEndian.PutUint32(b[4:], uint32(len(b)))
	return l.conn.Send(streamData, b)
}

// State returns StateActive when the link is in service.
func (l *Link) State() m3ua.State {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inServ {
		return m3ua.StateActive
	}
	return m3ua.StateDown
}

// stop ends the link with an error.
func (l *Link) stop(err error) {
	l.once.Do(func() {
		l.mu.Lock()
		l.inServ, l.err = false, err
		l.mu.Unlock()
		close(l.done)
	})
}

// Done is closed when the link ends.
func (l *Link) Done() <-chan struct{} { return l.done }

// Err returns why the link ended.
func (l *Link) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// Close takes the link out of service and ends the association.
func (l *Link) Close() error {
	l.sendStatus(StatusOutOfService)
	l.stop(sctp.ErrClosed)
	return l.conn.Close()
}

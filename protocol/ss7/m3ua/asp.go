package m3ua

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/protocol/ss7/sctp"
)

// Role is the side of an association.
type Role int

// The roles. D-PBX is an ASP (it starts ASPUP and ASPAC) towards a
// signalling gateway or a carrier, and a server towards an ASP, for
// example a second D-PBX (IPSP single exchange, RFC 4666 section
// 4.3.1).
const (
	RoleASP    Role = iota // the client: sends ASPUP and ASPAC
	RoleServer             // the server: answers them (SGP or IPSP server)
)

// State is the state of an ASP (RFC 4666 section 4.3.1).
type State int32

// The states.
const (
	StateDown State = iota
	StateInactive
	StateActive
)

// String returns the name of the state.
func (s State) String() string { return [...]string{"down", "inactive", "active"}[s] }

// Config is the configuration of one M3UA association.
type Config struct {
	Role           Role
	RoutingContext uint32        // 0 sends none
	TrafficMode    uint32        // 0 sends none; TrafficOverride, TrafficLoadshare or TrafficBroadcast
	ASPID          uint32        // 0 sends none
	Heartbeat      time.Duration // the BEAT interval; 0 for none
	Timeout        time.Duration // the wait for an ACK; 0 uses 2 s
	Log            *slog.Logger  // nil uses slog.Default
}

// Handler gets the events of an association. Any field can be nil.
type Handler struct {
	// Data gets each DATA message while the ASP is active. d.Data
	// points into a buffer that the next message reuses.
	Data func(rc uint32, d ProtocolData)
	// Destination tells that a point code became available or not
	// (DAVA, DUNA, or DRST as available).
	Destination func(pc uint32, available bool)
	// State tells each change of the ASP state.
	State func(State)
}

// Association is one M3UA association: the ASP state machine on an
// SCTP association. It is safe for concurrent use.
type Association struct {
	conn sctp.Conn
	cfg  Config
	h    Handler
	log  *slog.Logger

	state atomic.Int32
	acks  chan Type // the ACK types that the read loop got
	beat  atomic.Int64
	done  chan struct{}
	err   error // why the read loop ended; read after done
	once  sync.Once
	wbuf  sync.Pool
}

// ErrNotActive tells that the ASP is not active, so it cannot send DATA.
var ErrNotActive = errors.New("m3ua: ASP not active")

// Start runs the M3UA state machine on an SCTP association. As an ASP,
// it sends ASPUP and ASPAC and returns when the ASP is active. As a
// server, it returns at once; the far end makes it active.
//
//   - ctx: limits the start of an ASP; it does not stop the association.
//   - conn: the SCTP association; Close closes it.
//   - cfg: the configuration.
//   - h: the event handler.
func Start(ctx context.Context, conn sctp.Conn, cfg Config, h Handler) (*Association, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 2 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	a := &Association{conn: conn, cfg: cfg, h: h, log: cfg.Log, acks: make(chan Type, 4), done: make(chan struct{})}
	a.wbuf.New = func() any { b := make([]byte, 0, 512); return &b }
	go a.read()
	if cfg.Heartbeat > 0 {
		go a.heartbeat()
	}
	if cfg.Role == RoleServer {
		return a, nil
	}
	if err := a.request(ctx, a.aspUp(), TypeASPUpAck); err != nil {
		a.Close()
		return nil, fmt.Errorf("m3ua: ASPUP: %w", err)
	}
	if err := a.request(ctx, a.aspActive(), TypeASPAcAck); err != nil {
		a.Close()
		return nil, fmt.Errorf("m3ua: ASPAC: %w", err)
	}
	return a, nil
}

// State returns the ASP state.
func (a *Association) State() State { return State(a.state.Load()) }

// Done is closed when the association ends.
func (a *Association) Done() <-chan struct{} { return a.done }

// Err returns why the association ended, after Done is closed.
func (a *Association) Err() error {
	<-a.done
	return a.err
}

// setState changes the state and tells the handler.
func (a *Association) setState(s State) {
	if State(a.state.Swap(int32(s))) != s && a.h.State != nil {
		a.h.State(s)
	}
}

// aspUp makes an ASPUP message.
func (a *Association) aspUp() *Message {
	m := &Message{Type: TypeASPUp}
	if a.cfg.ASPID != 0 {
		m.AddUint32(TagASPID, a.cfg.ASPID)
	}
	return m
}

// aspActive makes an ASPAC message.
func (a *Association) aspActive() *Message {
	m := &Message{Type: TypeASPAc}
	if a.cfg.TrafficMode != 0 {
		m.AddUint32(TagTrafficMode, a.cfg.TrafficMode)
	}
	if a.cfg.RoutingContext != 0 {
		m.AddUint32(TagRoutingContext, a.cfg.RoutingContext)
	}
	return m
}

// request sends a message and waits for its ACK, with a resend after
// each timeout, up to 3 times.
func (a *Association) request(ctx context.Context, m *Message, ack Type) error {
	for range 3 {
		if err := a.send(0, m); err != nil {
			return err
		}
		t := time.NewTimer(a.cfg.Timeout)
		for waiting := true; waiting; {
			select {
			case got := <-a.acks:
				if got == ack {
					t.Stop()
					return nil
				}
			case <-t.C:
				waiting = false
			case <-a.done:
				t.Stop()
				return a.err
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			}
		}
	}
	return errors.New("no answer")
}

// send encodes and sends a message on a stream.
func (a *Association) send(stream uint16, m *Message) error {
	bp := a.wbuf.Get().(*[]byte)
	b := m.Append((*bp)[:0])
	err := a.conn.Send(stream, b)
	*bp = b
	a.wbuf.Put(bp)
	return err
}

// Send sends an MTP3 message in a DATA message. The SLS selects the
// stream, so that the messages of one call stay in order.
func (a *Association) Send(d ProtocolData) error {
	if a.State() != StateActive {
		return ErrNotActive
	}
	stream := 1 + uint16(d.SLS)%(a.conn.Streams()-1)
	return a.send(stream, NewData(a.cfg.RoutingContext, d))
}

// Announce tells the far end that point codes became available or
// unavailable (DAVA or DUNA). A server uses it for the destinations
// behind it.
func (a *Association) Announce(available bool, pcs ...uint32) error {
	t := TypeDUNA
	if available {
		t = TypeDAVA
	}
	m := &Message{Type: t}
	if a.cfg.RoutingContext != 0 {
		m.AddUint32(TagRoutingContext, a.cfg.RoutingContext)
	}
	return a.send(0, m.AddUint32(TagAffectedPC, pcs...))
}

// Close sends ASPDN as an ASP, then ends the association.
func (a *Association) Close() error {
	if a.cfg.Role == RoleASP && a.State() != StateDown {
		ctx, cancel := context.WithTimeout(context.Background(), a.cfg.Timeout)
		a.request(ctx, &Message{Type: TypeASPDown}, TypeASPDnAck)
		cancel()
	}
	a.stop(ErrClosed)
	return nil
}

// stop ends the association once, with a reason.
func (a *Association) stop(err error) {
	a.once.Do(func() {
		a.err = err
		a.conn.Close()
		a.setState(StateDown)
		close(a.done)
	})
}

// read handles each message until the association ends.
func (a *Association) read() {
	buf := make([]byte, MaxLen)
	for {
		n, stream, err := a.conn.Recv(buf)
		if err != nil {
			a.stop(err)
			return
		}
		m, err := Decode(buf[:n])
		if err != nil {
			a.log.Warn("m3ua: bad message", "err", err)
			code := ErrProtocolError
			if errors.Is(err, ErrVersion) {
				code = ErrInvalidVersion
			}
			a.sendError(code)
			continue
		}
		a.handle(m, stream)
	}
}

// handle acts on one message.
func (a *Association) handle(m *Message, stream uint16) {
	switch m.Type {
	case TypeData:
		a.data(m, stream)
	case TypeBeat:
		hb, _ := m.Get(TagHeartbeat)
		a.send(0, (&Message{Type: TypeBeatAck}).Add(TagHeartbeat, hb))
	case TypeBeatAck:
		a.beat.Store(time.Now().UnixNano())
	case TypeASPUpAck, TypeASPAcAck, TypeASPDnAck, TypeASPIaAck:
		// The read loop sets the state first, so that a DATA message
		// right after ASPAC ACK finds the ASP active.
		switch m.Type {
		case TypeASPUpAck, TypeASPIaAck:
			a.setState(StateInactive)
		case TypeASPAcAck:
			a.setState(StateActive)
		}
		select {
		case a.acks <- m.Type:
		default:
		}
	case TypeNotify, TypeError:
		a.log.Info("m3ua: "+m.Type.String(), "status", statusText(m))
	case TypeDUNA, TypeDAVA, TypeDRST:
		a.destinations(m)
	case TypeSCON, TypeDUPU:
		a.log.Info("m3ua: "+m.Type.String(), "pc", affected(m))
	case TypeASPUp, TypeASPAc, TypeASPDown, TypeASPIa, TypeDAUD:
		if a.cfg.Role != RoleServer {
			a.sendError(ErrUnexpectedMessage)
			return
		}
		a.serve(m)
	default:
		if c := m.Type.Class(); c != ClassMGMT && c != ClassXFER && c != ClassSSNM && c != ClassASPSM && c != ClassASPTM {
			a.sendError(ErrUnsupportedClass)
		} else {
			a.sendError(ErrUnsupportedType)
		}
	}
}

// data delivers a DATA message to the handler.
func (a *Association) data(m *Message, stream uint16) {
	if stream == 0 {
		a.sendError(ErrInvalidStreamID)
		return
	}
	if a.State() != StateActive {
		a.sendError(ErrUnexpectedMessage)
		return
	}
	v, ok := m.Get(TagProtocolData)
	if !ok {
		a.sendError(ErrMissingParameter)
		return
	}
	d, err := ParseProtocolData(v)
	if err != nil {
		a.sendError(ErrInvalidParameterVal)
		return
	}
	rc, _ := m.Uint32(TagRoutingContext)
	if a.h.Data != nil {
		a.h.Data(rc, d)
	}
}

// destinations tells the handler the point codes of DUNA, DAVA or DRST.
func (a *Association) destinations(m *Message) {
	if a.h.Destination == nil {
		return
	}
	for _, pc := range affected(m) {
		a.h.Destination(pc, m.Type != TypeDUNA)
	}
}

// serve answers the ASP messages as a server.
func (a *Association) serve(m *Message) {
	switch m.Type {
	case TypeASPUp:
		a.send(0, &Message{Type: TypeASPUpAck})
		a.setState(StateInactive)
		a.notify(2) // AS-INACTIVE
	case TypeASPAc:
		if a.State() == StateDown {
			a.sendError(ErrUnexpectedMessage)
			return
		}
		if rc, ok := m.Uint32(TagRoutingContext); ok && a.cfg.RoutingContext != 0 && rc != a.cfg.RoutingContext {
			a.sendError(ErrInvalidRoutingCtx)
			return
		}
		ack := &Message{Type: TypeASPAcAck}
		if tm, ok := m.Uint32(TagTrafficMode); ok {
			ack.AddUint32(TagTrafficMode, tm)
		}
		if a.cfg.RoutingContext != 0 {
			ack.AddUint32(TagRoutingContext, a.cfg.RoutingContext)
		}
		a.send(0, ack)
		a.setState(StateActive)
		a.notify(3) // AS-ACTIVE
	case TypeASPIa:
		a.send(0, &Message{Type: TypeASPIaAck})
		a.setState(StateInactive)
		a.notify(2)
	case TypeASPDown:
		a.send(0, &Message{Type: TypeASPDnAck})
		a.setState(StateDown)
	case TypeDAUD:
		// No point code is known to be down: all are available.
		if pcs := affected(m); len(pcs) > 0 {
			a.Announce(true, pcs...)
		}
	}
}

// notify sends an AS state change (status type 1) with a status.
func (a *Association) notify(info uint16) {
	m := &Message{Type: TypeNotify}
	var st [4]byte
	binary.BigEndian.PutUint16(st[0:], 1)
	binary.BigEndian.PutUint16(st[2:], info)
	m.Add(TagStatus, st[:])
	if a.cfg.RoutingContext != 0 {
		m.AddUint32(TagRoutingContext, a.cfg.RoutingContext)
	}
	a.send(0, m)
}

// sendError sends an ERR message with a code.
func (a *Association) sendError(code uint32) {
	a.send(0, (&Message{Type: TypeError}).AddUint32(TagErrorCode, code))
}

// heartbeat sends BEAT each interval and ends the association if no
// BEAT ACK came in 3 intervals.
func (a *Association) heartbeat() {
	t := time.NewTicker(a.cfg.Heartbeat)
	defer t.Stop()
	a.beat.Store(time.Now().UnixNano())
	for {
		select {
		case <-t.C:
			if time.Since(time.Unix(0, a.beat.Load())) > 3*a.cfg.Heartbeat {
				a.log.Warn("m3ua: no heartbeat answer")
				a.stop(errors.New("m3ua: heartbeat lost"))
				return
			}
			a.send(0, (&Message{Type: TypeBeat}).Add(TagHeartbeat, []byte("dpbx")))
		case <-a.done:
			return
		}
	}
}

// affected returns the point codes of an Affected Point Code
// parameter. The mask byte of each entry is ignored.
func affected(m *Message) []uint32 {
	v, _ := m.Get(TagAffectedPC)
	var pcs []uint32
	for ; len(v) >= 4; v = v[4:] {
		pcs = append(pcs, binary.BigEndian.Uint32(v)&0xffffff)
	}
	return pcs
}

// statusText returns the status or error code of NTFY or ERR, for logs.
func statusText(m *Message) string {
	if v, ok := m.Get(TagStatus); ok && len(v) == 4 {
		return fmt.Sprintf("type %d info %d", binary.BigEndian.Uint16(v), binary.BigEndian.Uint16(v[2:]))
	}
	if c, ok := m.Uint32(TagErrorCode); ok {
		return fmt.Sprintf("error 0x%02x", c)
	}
	return ""
}

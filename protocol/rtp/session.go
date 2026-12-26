package rtp

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/system/qos"
)

// Session is one RTP stream on a UDP socket. It implements
// media.Endpoint, so the core can bridge it like any other endpoint.
//
// One goroutine reads (ReadFrame) and one goroutine writes
// (WriteFrame); they can be different goroutines. When a bridge stops
// and starts again, an old reader and a new reader can overlap for a
// short time: the reads are then done one after the other, and no
// packet is lost (see recv).
type Session struct {
	conn   *net.UDPConn
	format media.Format
	pt     uint8 // the payload type of the media codec
	evPT   uint8 // the payload type of telephone-event; 0 if not negotiated
	cnPT   uint8 // the payload type of comfort noise (RFC 3389); 0 if not negotiated
	latch  bool  // learn the remote address from the first packet (symmetric RTP)

	remote  atomic.Pointer[netip.AddrPort]
	latched atomic.Bool
	paused  atomic.Bool // WriteFrame drops frames, for example while the call is on hold
	noCN    atomic.Bool // comfort noise is off: the call is in data mode
	held    atomic.Bool // the far end put the call on hold
	cipher  atomic.Pointer[Cipher]
	checker atomic.Pointer[Checker]
	dtls    atomic.Pointer[DTLSHandler]
	bundle  atomic.Pointer[Bundle] // the bundled video; nil for none (bundle.go)
	tap     atomic.Pointer[Tap]    // gets each packet for a capture; nil for none

	// Reader state. readMu is held for all of a read.
	readMu  sync.Mutex
	kept    []byte            // a packet that arrived after the context of its reader ended
	keptOf  netip.AddrPort    // the source of kept
	inject  chan *media.Frame // event frames from SIP INFO, read before the socket
	eventTS uint32            // the timestamp of the last injected event
	rbuf    [1500]byte
	dbuf    [1500]byte // the decrypted packet of an SRTP session
	pkt     Packet
	statsMu sync.Mutex
	stats   *Stats

	// Writer state.
	wbuf      []byte
	ebuf      []byte // the encrypted packet of an SRTP session
	ssrc      uint32
	started   bool
	seqOffset uint16
	tsOffset  uint32
}

// SessionConfig is the configuration of a Session.
type SessionConfig struct {
	Format media.Format
	PT     uint8 // the negotiated payload type of Format.Codec
	// EventPT is the negotiated payload type of telephone-event (RFC
	// 4733), or 0 if the other side has none. 0 is PCMU, so it is never
	// the payload type of telephone-event.
	EventPT uint8
	// CNPT is the negotiated payload type of comfort noise (RFC 3389),
	// normally 13, or 0 if it is not negotiated. Only voice calls
	// negotiate it.
	CNPT   uint8
	Remote netip.AddrPort // from the SDP of the other side
	// Latch makes the session send to the address of the first packet
	// that it receives, in place of Remote. This lets a phone behind
	// NAT work. Keep it on unless the other side is a trusted trunk.
	Latch bool
	// Cipher encrypts and decrypts the packets (SRTP), or is nil for
	// plain RTP.
	Cipher Cipher
	// Checker answers the ICE connectivity checks (STUN) that arrive
	// on the socket, or is nil if ICE is not negotiated.
	Checker Checker
	// DSCP is the DSCP value (RFC 2474) of the packets that the
	// session sends, for example 46 (EF) for voice; 0 for none.
	DSCP int
}

// Checker answers the STUN connectivity checks of ICE on the RTP
// socket. Only the reader goroutine of the session calls it.
type Checker interface {
	// Handle answers one STUN packet from the address from. It returns
	// the response, and true if the check nominates from as the
	// address of the media.
	Handle(pkt []byte, from netip.AddrPort) ([]byte, bool, error)
}

// DTLSHandler takes the DTLS packets that arrive on the socket, for
// DTLS-SRTP. Only the reader goroutine of the session calls it.
type DTLSHandler interface {
	// Handle takes one DTLS packet from the address from. It must copy
	// the packet if it keeps it.
	Handle(pkt []byte, from netip.AddrPort)
}

// isDTLS tells if a packet is DTLS: the first byte is 20 to 63 (RFC
// 7983).
func isDTLS(pkt []byte) bool { return len(pkt) > 0 && pkt[0] >= 20 && pkt[0] <= 63 }

// isSTUN tells if a packet is STUN, not RTP: STUN starts with a byte of
// 0 to 3 (RFC 7983), and RTP with 0x80 or higher.
func isSTUN(pkt []byte) bool { return len(pkt) >= 20 && pkt[0] < 4 }

// Cipher encrypts the RTP packets that a session sends and decrypts the
// packets that it receives, for example SRTP (RFC 3711). Encrypt and
// Decrypt can run at the same time in two goroutines.
type Cipher interface {
	// Encrypt appends the encrypted form of the packet pkt to dst.
	Encrypt(dst, pkt []byte) ([]byte, error)
	// Decrypt appends the plain packet of the encrypted packet pkt to
	// dst. It fails if the packet is not authentic.
	Decrypt(dst, pkt []byte) ([]byte, error)
}

// Listen opens a UDP socket for a session.
//
//   - local: the local address; port 0 selects a free port.
//   - cfg: the session configuration.
func Listen(local netip.AddrPort, cfg SessionConfig) (*Session, error) {
	conn, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(local))
	if err != nil {
		return nil, err
	}
	if cfg.DSCP > 0 {
		// A mark that cannot be set does not stop the call.
		qos.SetConn(conn, cfg.DSCP)
	}
	s := &Session{
		conn: conn, format: cfg.Format, pt: cfg.PT, evPT: cfg.EventPT, cnPT: cfg.CNPT, latch: cfg.Latch,
		stats:  NewStats(cfg.Format.Clock()),
		wbuf:   make([]byte, 0, HeaderSize+media.MaxPayload),
		ebuf:   make([]byte, 0, HeaderSize+media.MaxPayload+16),
		ssrc:   rand.Uint32(),
		inject: make(chan *media.Frame, 16),
	}
	s.SetRemote(cfg.Remote)
	s.SetCipher(cfg.Cipher)
	s.SetChecker(cfg.Checker)
	return s, nil
}

// SetDTLS sets the DTLS handler of the session. nil drops DTLS
// packets.
func (s *Session) SetDTLS(h DTLSHandler) {
	if h == nil {
		s.dtls.Store(nil)
		return
	}
	s.dtls.Store(&h)
}

// WritePacket sends a packet that is not RTP, for example DTLS, on the
// socket.
//
//   - pkt: the packet.
//   - to: the address; if it is not valid, the remote address.
func (s *Session) WritePacket(pkt []byte, to netip.AddrPort) error {
	if !to.IsValid() {
		to = *s.remote.Load()
	}
	if !to.IsValid() {
		return nil
	}
	_, err := s.send(pkt, to)
	return err
}

// Tap gets each packet that a session sends or receives, as it is on
// the network (encrypted for SRTP), for a packet capture. It runs in
// the goroutine of the reader or the writer: it must be fast and must
// not keep pkt.
//
//   - out: the session sent the packet.
//   - local, remote: the addresses of the packet.
type Tap func(out bool, local, remote netip.AddrPort, pkt []byte)

// SetTap sets the tap of the session; nil removes it.
func (s *Session) SetTap(t Tap) {
	if t == nil {
		s.tap.Store(nil)
		return
	}
	s.tap.Store(&t)
}

// send writes one packet to the socket and gives it to the tap.
func (s *Session) send(pkt []byte, to netip.AddrPort) (int, error) {
	n, err := s.conn.WriteToUDPAddrPort(pkt, to)
	if t := s.tap.Load(); t != nil && err == nil {
		(*t)(true, s.LocalAddr(), to, pkt)
	}
	return n, err
}

// SetChecker sets the ICE checker of the session. nil drops STUN
// packets.
func (s *Session) SetChecker(c Checker) {
	if c == nil {
		s.checker.Store(nil)
		return
	}
	s.checker.Store(&c)
}

// SetCipher sets the cipher of the session, for example when the SDP
// answer brings the keys, or when a re-INVITE changes them. nil sends
// and receives plain RTP.
func (s *Session) SetCipher(c Cipher) {
	if c == nil {
		s.cipher.Store(nil)
		return
	}
	s.cipher.Store(&c)
}

// Secure tells if the session encrypts its packets.
func (s *Session) Secure() bool { return s.cipher.Load() != nil }

// Configure sets the format, the payload types and the remote address
// after the socket is open, for example when the SDP answer arrives
// after the offer. Call it before the first ReadFrame or WriteFrame.
//
//   - format, pt: the media format and its payload type.
//   - eventPT: the payload type of telephone-event, or 0.
//   - cnPT: the payload type of comfort noise, or 0.
//   - remote: the address from the SDP of the other side.
func (s *Session) Configure(format media.Format, pt, eventPT, cnPT uint8, remote netip.AddrPort) {
	s.format, s.pt, s.evPT, s.cnPT = format, pt, eventPT, cnPT
	s.stats = NewStats(format.Clock())
	s.SetRemote(remote)
}

// LocalAddr returns the local address of the socket, for the SDP.
func (s *Session) LocalAddr() netip.AddrPort {
	return s.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

// SetRemote changes the address that WriteFrame sends to, for example
// after a re-INVITE.
func (s *Session) SetRemote(a netip.AddrPort) { s.remote.Store(&a) }

// Move sends to a new remote address, for example after a re-INVITE.
// A latching session learns the address again from the next packet.
//
//   - a: the new address from the SDP.
func (s *Session) Move(a netip.AddrPort) {
	s.SetRemote(a)
	s.latched.Store(false)
}

// SetSending starts or stops the sending of frames. A stopped session
// drops the frames that WriteFrame gets, but keeps the sequence
// numbers and timestamps, so the far end sees a gap when it starts
// again.
//
//   - on: false stops, true starts.
func (s *Session) SetSending(on bool) { s.paused.Store(!on) }

// SetHeld records that the far end put the call on hold (true) or took
// it off hold (false). A bridge plays music on hold to the other side
// while Held is true.
func (s *Session) SetHeld(on bool) { s.held.Store(on) }

// Held tells if the far end put the call on hold.
func (s *Session) Held() bool { return s.held.Load() }

// SetComfortNoise turns the comfort noise packets on or off. Off, the
// session drops the comfort noise packets that it gets and does not send
// any. A call that changes to data mode turns it off, so that a modem
// app never gets a comfort noise frame.
//
//   - on: true if comfort noise is negotiated and the call is in voice
//     mode.
func (s *Session) SetComfortNoise(on bool) { s.noCN.Store(!on) }

// InjectEvent gives a key to the reader of the session as a telephone
// event frame (RFC 4733), as if it came in RTP: for example a key from
// a SIP INFO request. The reader gets it before the next packet, at
// most one poll interval (100 ms) later. It returns false if the key
// is not a DTMF key, or if 16 keys wait already.
//
//   - key: '0'-'9', '*', '#' or 'A'-'D'.
func (s *Session) InjectEvent(key byte) bool {
	code, ok := media.EventCode(key)
	if !ok {
		return false
	}
	f := media.NewFrame(s.format, 0)
	// Each key has its own timestamp, so that a reader that drops the
	// repeated end packets of one event keeps each key.
	ts := atomic.AddUint32(&s.eventTS, 1) + uint32(time.Now().UnixNano())
	f.Event, f.Timestamp, f.Marker = true, ts, true
	f.Payload = media.Event{Code: code, End: true, Volume: 10, Duration: 800}.Append(f.Payload)
	select {
	case s.inject <- f:
		return true
	default:
		f.Release()
		return false
	}
}

// Format returns the format of the session.
func (s *Session) Format() media.Format { return s.format }

// Report returns the receive statistics now.
func (s *Session) Report() Report {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	return s.stats.Report()
}

// pollInterval is how often a blocked ReadFrame checks its context.
const pollInterval = 100 * time.Millisecond

// ReadFrame returns the next media frame, telephone event or comfort
// noise. An event frame has Event set and the RFC 4733 payload. A
// comfort noise frame has CN set and the RFC 3389 payload. It drops
// packets with another payload type and packets that are not RTP.
func (s *Session) ReadFrame(ctx context.Context) (*media.Frame, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	for {
		select {
		case f := <-s.inject:
			return f, nil
		default:
		}
		n, from, err := s.recv(ctx, s.rbuf[:])
		if err == errPoll {
			continue // check the injected events again
		}
		if err != nil {
			return nil, err
		}
		pkt := s.rbuf[:n]
		if isSTUN(pkt) {
			s.check(pkt, from)
			continue
		}
		if isDTLS(pkt) {
			if h := s.dtls.Load(); h != nil {
				(*h).Handle(pkt, from)
			}
			continue
		}
		if b := s.bundle.Load(); b != nil && b.take(pkt) {
			continue // video or RTCP of the bundle
		}
		if c := s.cipher.Load(); c != nil {
			// A packet that is not authentic is dropped before the
			// session latches to its address.
			if pkt, err = (*c).Decrypt(s.dbuf[:0], pkt); err != nil {
				continue
			}
		}
		if s.pkt.Parse(pkt) != nil || len(s.pkt.Payload) > media.MaxPayload {
			continue
		}
		event := s.evPT != 0 && s.pkt.PayloadType == s.evPT
		noise := s.cnPT != 0 && s.pkt.PayloadType == s.cnPT && !s.noCN.Load()
		if !event && !noise && s.pkt.PayloadType != s.pt {
			continue
		}
		if s.latch && !s.latched.Load() {
			s.SetRemote(from)
			s.latched.Store(true)
		}
		now := time.Now()
		s.statsMu.Lock()
		s.stats.Update(s.pkt.Seq, s.pkt.Timestamp, now)
		s.statsMu.Unlock()

		f := media.NewFrame(s.format, len(s.pkt.Payload))
		copy(f.Payload, s.pkt.Payload)
		f.Seq, f.Timestamp = s.pkt.Seq, s.pkt.Timestamp
		f.Event, f.CN, f.Marker = event, noise, s.pkt.Marker
		return f, nil
	}
}

// ReadDatagram reads one whole packet with no RTP processing, for
// media that is not RTP: for example T.38 over UDPTL after the call
// changed to fax (media.PacketEndpoint). Do not call it while a
// ReadFrame runs. A latching session learns the address from the first
// packet.
//
//   - buf: the buffer; a longer packet is cut.
func (s *Session) ReadDatagram(ctx context.Context, buf []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	for {
		n, from, err := s.recv(ctx, buf)
		if err == errPoll {
			continue
		}
		if err != nil {
			return 0, err
		}
		if isSTUN(buf[:n]) {
			s.check(buf[:n], from)
			continue
		}
		if s.latch && !s.latched.Load() {
			if s.isMediaRTP(buf[:n]) {
				// A late audio packet must not latch the session
				// after a change to other media.
				continue
			}
			s.SetRemote(from)
			s.latched.Store(true)
		}
		return n, nil
	}
}

// WriteDatagram sends one whole packet to the remote address, with no
// RTP processing (media.PacketEndpoint). It drops the packet if the
// session has no address yet.
func (s *Session) WriteDatagram(_ context.Context, pkt []byte) error {
	remote := *s.remote.Load()
	if !remote.IsValid() {
		return nil
	}
	_, err := s.send(pkt, remote)
	if errors.Is(err, net.ErrClosed) {
		return media.ErrClosed
	}
	return err
}

// check answers an ICE connectivity check. A check that nominates its
// address moves the media to that address, also for a session that
// does not latch.
//
//   - pkt: the STUN packet.
//   - from: the address that sent it.
func (s *Session) check(pkt []byte, from netip.AddrPort) {
	c := s.checker.Load()
	if c == nil {
		return
	}
	res, nominate, err := (*c).Handle(pkt, from)
	if err != nil {
		return
	}
	s.send(res, from)
	if nominate {
		if cur := s.remote.Load(); *cur != from {
			s.SetRemote(from)
		}
		s.latched.Store(true)
	}
}

// WriteFrame sends a frame and releases it. It keeps the gaps in the
// sequence numbers and timestamps of the frames, so the far end sees
// the same loss as the near end; only the start values change. It
// sends an event frame with the payload type of telephone-event, or
// drops it if the other side has none. It sends a comfort noise frame
// with the payload type of comfort noise, or drops it.
func (s *Session) WriteFrame(_ context.Context, f *media.Frame) error {
	defer f.Release()
	pt := s.pt
	switch {
	case f.Event:
		if s.evPT == 0 {
			return nil
		}
		pt = s.evPT
	case f.CN:
		if s.cnPT == 0 || s.noCN.Load() {
			return nil
		}
		pt = s.cnPT
	}
	if !s.started {
		s.started = true
		s.seqOffset = uint16(rand.Uint32()) - f.Seq
		s.tsOffset = rand.Uint32() - f.Timestamp
	}
	p := Packet{
		Marker:      f.Marker,
		PayloadType: pt,
		Seq:         f.Seq + s.seqOffset,
		Timestamp:   f.Timestamp + s.tsOffset,
		SSRC:        s.ssrc,
		Payload:     f.Payload,
	}
	s.wbuf = p.Append(s.wbuf[:0])
	remote := *s.remote.Load()
	if !remote.IsValid() || s.paused.Load() {
		return nil // no address yet or on hold: drop, as a phone does
	}
	out := s.wbuf
	if c := s.cipher.Load(); c != nil {
		var err error
		if s.ebuf, err = (*c).Encrypt(s.ebuf[:0], s.wbuf); err != nil {
			// For example DTLS-SRTP before the handshake: drop the
			// frame, as on hold, and keep the call.
			return nil
		}
		out = s.ebuf
	}
	_, err := s.send(out, remote)
	if errors.Is(err, net.ErrClosed) {
		return media.ErrClosed
	}
	return err
}

// Close closes the socket, and the DTLS handler if it has a Close
// method.
func (s *Session) Close() error {
	if b := s.bundle.Load(); b != nil {
		b.close()
	}
	if h := s.dtls.Load(); h != nil {
		if c, ok := (*h).(io.Closer); ok {
			c.Close()
		}
	}
	return s.conn.Close()
}

// isMediaRTP tells if pkt looks like an RTP packet of the session: RTP
// version 2 with one of its payload types.
func (s *Session) isMediaRTP(pkt []byte) bool {
	if len(pkt) < 12 || pkt[0]>>6 != 2 {
		return false
	}
	pt := pkt[1] & 0x7f
	return pt == s.pt || (s.evPT != 0 && pt == s.evPT) || (s.cnPT != 0 && pt == s.cnPT)
}

// errPoll tells that recv got no packet in one poll interval.
var errPoll = errors.New("rtp: no packet")

// recv reads the next packet of the socket into buf. It waits for one
// poll interval at most, and then returns errPoll. A packet that
// arrives after ctx ends is kept, and the next read returns it: a
// bridge that stops and starts again loses no packet. s.readMu is held.
//
//   - ctx: ends the wait.
//   - buf: gets the packet; at least 1500 bytes.
func (s *Session) recv(ctx context.Context, buf []byte) (int, netip.AddrPort, error) {
	if s.kept != nil {
		n := copy(buf, s.kept)
		s.kept = nil
		return n, s.keptOf, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, netip.AddrPort{}, err
	}
	s.conn.SetReadDeadline(time.Now().Add(pollInterval))
	n, from, err := s.conn.ReadFromUDPAddrPort(buf)
	if t := s.tap.Load(); t != nil && err == nil {
		(*t)(false, s.LocalAddr(), from, buf[:n])
	}
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return 0, netip.AddrPort{}, errPoll
		}
		if errors.Is(err, net.ErrClosed) {
			return 0, netip.AddrPort{}, media.ErrClosed
		}
		return 0, netip.AddrPort{}, err
	}
	if err := ctx.Err(); err != nil {
		s.kept, s.keptOf = append([]byte(nil), buf[:n]...), from
		return 0, netip.AddrPort{}, err
	}
	return n, from, nil
}

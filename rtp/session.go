package rtp

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
)

// Session is one RTP stream on a UDP socket. It implements
// media.Endpoint, so the core can bridge it like any other endpoint.
//
// One goroutine reads (ReadFrame) and one goroutine writes
// (WriteFrame); they can be different goroutines.
type Session struct {
	conn   *net.UDPConn
	format media.Format
	pt     uint8 // the payload type of the media codec
	latch  bool  // learn the remote address from the first packet (symmetric RTP)

	remote  atomic.Pointer[netip.AddrPort]
	latched atomic.Bool
	paused  atomic.Bool // WriteFrame drops frames, for example while the call is on hold

	// Reader state.
	rbuf    [1500]byte
	pkt     Packet
	statsMu sync.Mutex
	stats   *Stats

	// Writer state.
	wbuf      []byte
	ssrc      uint32
	started   bool
	seqOffset uint16
	tsOffset  uint32
}

// SessionConfig is the configuration of a Session.
type SessionConfig struct {
	Format media.Format
	PT     uint8          // the negotiated payload type of Format.Codec
	Remote netip.AddrPort // from the SDP of the other side
	// Latch makes the session send to the address of the first packet
	// that it receives, in place of Remote. This lets a phone behind
	// NAT work. Keep it on unless the other side is a trusted trunk.
	Latch bool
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
	s := &Session{
		conn: conn, format: cfg.Format, pt: cfg.PT, latch: cfg.Latch,
		stats: NewStats(cfg.Format.Rate),
		wbuf:  make([]byte, 0, HeaderSize+media.MaxPayload),
		ssrc:  rand.Uint32(),
	}
	s.SetRemote(cfg.Remote)
	return s, nil
}

// Configure sets the format, payload type and remote address after the
// socket is open, for example when the SDP answer arrives after the
// offer. Call it before the first ReadFrame or WriteFrame.
func (s *Session) Configure(format media.Format, pt uint8, remote netip.AddrPort) {
	s.format, s.pt = format, pt
	s.stats = NewStats(format.Rate)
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

// ReadFrame returns the next media frame. It drops packets with another
// payload type (for example telephone-event) and packets that are not
// RTP.
func (s *Session) ReadFrame(ctx context.Context) (*media.Frame, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.conn.SetReadDeadline(time.Now().Add(pollInterval))
		n, from, err := s.conn.ReadFromUDPAddrPort(s.rbuf[:])
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			if errors.Is(err, net.ErrClosed) {
				return nil, media.ErrClosed
			}
			return nil, err
		}
		if s.pkt.Parse(s.rbuf[:n]) != nil || s.pkt.PayloadType != s.pt || len(s.pkt.Payload) > media.MaxPayload {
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
		return f, nil
	}
}

// WriteFrame sends a frame and releases it. It keeps the gaps in the
// sequence numbers and timestamps of the frames, so the far end sees
// the same loss as the near end; only the start values change.
func (s *Session) WriteFrame(_ context.Context, f *media.Frame) error {
	defer f.Release()
	if !s.started {
		s.started = true
		s.seqOffset = uint16(rand.Uint32()) - f.Seq
		s.tsOffset = rand.Uint32() - f.Timestamp
	}
	p := Packet{
		PayloadType: s.pt,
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
	_, err := s.conn.WriteToUDPAddrPort(s.wbuf, remote)
	if errors.Is(err, net.ErrClosed) {
		return media.ErrClosed
	}
	return err
}

// Close closes the socket.
func (s *Session) Close() error { return s.conn.Close() }

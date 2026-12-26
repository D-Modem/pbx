package sccp

import (
	"net/netip"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/modules/internal/station"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sccp"
)

// pmedia is the audio of one call of a phone: an RTP session. The audio
// flows after the phone answers OpenReceiveChannel with the address of
// its RTP port (station.Media).
type pmedia struct {
	p     *phone
	ref   uint32 // the call reference
	codec codec
	sess  *rtp.Session

	mu      sync.Mutex
	opening bool // OpenReceiveChannel was sent
	closed  bool
}

// Media makes the audio of a call: an RTP session on the local address
// of the TCP session of the phone.
func (p *phone) Media(l station.Line) (station.Media, error) {
	cd := *p.codec.Load()
	s, err := rtp.Listen(netip.AddrPortFrom(p.local, 0), rtp.SessionConfig{Format: cd.format, PT: cd.pt,
		Latch: true, DSCP: p.c.cfg.DSCP})
	if err != nil {
		return nil, err
	}
	pm := &pmedia{p: p, ref: l.Ref, codec: cd, sess: s}
	p.mu.Lock()
	p.calls[l.Ref] = pm
	p.mu.Unlock()
	return pm, nil
}

// Endpoint returns the RTP session.
func (m *pmedia) Endpoint() media.Endpoint { return m.sess }

// stream returns the stream of the call for the messages.
func (m *pmedia) stream(remote netip.AddrPort) sccp.Stream {
	return sccp.Stream{Ref: m.ref, Codec: m.codec.id, Ptime: uint32(m.codec.format.Ptime.Milliseconds()), Remote: remote}
}

// Open asks the phone to open its RTP port, once.
func (m *pmedia) Open() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.opening || m.closed {
		return
	}
	m.opening = true
	m.p.send(sccp.NewOpenReceiveChannel(m.stream(netip.AddrPort{})))
}

// opened takes the RTP address of the phone, and tells the phone where
// to send its RTP.
func (m *pmedia) opened(a sccp.OpenAck) {
	if a.Status != 0 || !a.Addr.IsValid() {
		m.p.log.Warn("sccp: the phone did not open its RTP port", "ref", m.ref, "status", a.Status)
		return
	}
	m.sess.SetRemote(a.Addr)
	local := netip.AddrPortFrom(m.p.local, m.sess.LocalAddr().Port())
	m.p.send(sccp.NewStartMedia(m.stream(local), m.p.version))
}

// Close stops the RTP of the phone and closes the session.
func (m *pmedia) Close() {
	m.mu.Lock()
	opening := m.opening
	m.closed = true
	m.mu.Unlock()
	if opening {
		m.p.send(sccp.NewCloseReceiveChannel(m.ref), sccp.NewStopMedia(m.ref))
	}
	m.p.mu.Lock()
	delete(m.p.calls, m.ref)
	m.p.mu.Unlock()
	m.sess.Close()
}

// Key gives a key of the phone to the reader of the audio, as a DTMF
// event.
func (m *pmedia) Key(d byte) { m.sess.InjectEvent(d) }

// SetData turns comfort noise off for a modem or fax call.
func (m *pmedia) SetData(on bool) { m.sess.SetComfortNoise(!on) }

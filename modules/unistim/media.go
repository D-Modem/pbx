package unistim

import (
	"net/netip"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/modules/internal/station"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/unistim"
)

// pmedia is the audio of one call of a phone: an RTP session. The
// phone gets the address of the session in the request that opens its
// audio stream, and gets the RTP on its fixed port (station.Media).
type pmedia struct {
	p    *phone
	sess *rtp.Session

	mu     sync.Mutex
	opened bool // the request that opens the stream was sent
	closed bool
}

// Media makes the audio of a call: an RTP session on the address of
// D-PBX for the phone. The RTP goes to the fixed RTP port of the phone.
func (p *phone) Media(station.Line) (station.Media, error) {
	c := p.c
	s, err := rtp.Listen(netip.AddrPortFrom(p.local, 0), rtp.SessionConfig{Format: c.codec.format, PT: c.codec.pt,
		Latch: true, DSCP: c.cfg.DSCP})
	if err != nil {
		return nil, err
	}
	s.SetRemote(netip.AddrPortFrom(p.addr.Addr(), c.phonePort))
	return &pmedia{p: p, sess: s}, nil
}

// Endpoint returns the RTP session.
func (m *pmedia) Endpoint() media.Endpoint { return m.sess }

// Open asks the phone to open its audio stream, once.
func (m *pmedia) Open() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.opened || m.closed {
		return
	}
	m.opened = true
	c := m.p.c
	m.p.send(unistim.OpenAudio(c.codec.pt, c.phonePort,
		netip.AddrPortFrom(m.p.local, m.sess.LocalAddr().Port()))...)
}

// Close stops the audio stream of the phone and closes the session.
func (m *pmedia) Close() {
	m.mu.Lock()
	opened := m.opened
	m.closed = true
	m.mu.Unlock()
	if opened {
		m.p.send(unistim.CloseAudio())
	}
	m.sess.Close()
}

// Key gives a key of the phone to the reader of the audio, as a DTMF
// event.
func (m *pmedia) Key(d byte) { m.sess.InjectEvent(d) }

// SetData turns comfort noise off for a modem or fax call.
func (m *pmedia) SetData(on bool) { m.sess.SetComfortNoise(!on) }

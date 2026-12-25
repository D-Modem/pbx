package sip

import (
	"net/netip"

	"github.com/D-Modem/pbx/protocol/rtp"
)

// MediaTap gets each RTP packet of the calls, for a packet capture. It
// runs in the goroutine of the reader or the writer of a session: it
// must be fast and must not keep pkt.
//
//   - callID: the SIP Call-ID of the call.
//   - out: D-PBX sent the packet.
//   - local, remote: the addresses of the packet.
type MediaTap func(callID string, out bool, local, remote netip.AddrPort, pkt []byte)

// SetMediaTap sets the tap that gets the RTP packets of all calls,
// also the calls that started before; nil removes it.
func (c *Channel) SetMediaTap(t MediaTap) {
	if t == nil {
		c.mediaTap.Store(nil)
		return
	}
	c.mediaTap.Store(&t)
}

// tapRTP connects a session of the call callID to the media tap of
// the channel. A session with no tap set costs one atomic load for
// each packet.
//
//   - s: the session; nil does nothing.
//   - callID: the SIP Call-ID of the call.
func (c *Channel) tapRTP(s *rtp.Session, callID string) {
	if s == nil {
		return
	}
	s.SetTap(func(out bool, local, remote netip.AddrPort, pkt []byte) {
		if t := c.mediaTap.Load(); t != nil {
			(*t)(callID, out, local, remote, pkt)
		}
	})
}

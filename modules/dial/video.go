package dial

import (
	"context"
	"strings"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// ptMap returns the payload type changes from the video codecs of one
// side to the codecs of the other side, by codec name and clock rate.
// It has only the payload types that change.
func ptMap(from, to []module.VideoCodec) map[uint8]uint8 {
	m := make(map[uint8]uint8)
	for _, f := range from {
		for _, t := range to {
			if strings.EqualFold(f.Name, t.Name) && f.Rate == t.Rate {
				if f.PT != t.PT {
					m[f.PT] = t.PT
				}
				break
			}
		}
	}
	return m
}

// ptRewriter is a video endpoint that changes the payload type of the
// RTP packets that it sends, so that the far end gets the payload types
// of its own SDP. RTCP packets go with no change.
type ptRewriter struct {
	media.PacketEndpoint
	pts map[uint8]uint8
}

// WriteDatagram sends a packet with the payload type of this side.
func (w *ptRewriter) WriteDatagram(ctx context.Context, pkt []byte) error {
	if len(w.pts) > 0 && len(pkt) >= 12 && pkt[0]>>6 == 2 && !isRTCP(pkt) {
		if to, ok := w.pts[pkt[1]&0x7f]; ok {
			pkt[1] = pkt[1]&0x80 | to
		}
	}
	return w.PacketEndpoint.WriteDatagram(ctx, pkt)
}

// isRTCP tells if a packet on a multiplexed port is RTCP: its packet
// type is 192 to 223 (RFC 5761 section 4).
func isRTCP(pkt []byte) bool { return pkt[1] >= 192 && pkt[1] <= 223 }

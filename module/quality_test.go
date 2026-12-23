package module

import (
	"testing"
	"time"
)

// measuredLeg is a leg that measures its media. The embedded Leg is
// nil: the test calls no other method.
type measuredLeg struct {
	Leg
	q MediaQuality
}

func (l measuredLeg) MediaQuality() MediaQuality { return l.q }

// TestPeerQuality checks the quality of the peer leg in the notes, and
// the loss in percent.
func TestPeerQuality(t *testing.T) {
	var n *Notes
	if n.PeerQuality().Known() {
		t.Error("nil notes must give no quality")
	}
	n = &Notes{}
	if n.PeerQuality().Known() {
		t.Error("no peer leg must give no quality")
	}
	q := MediaQuality{Received: 990, Lost: 10, Jitter: 3 * time.Millisecond, MOS: 4.1}
	n.SetPeerLeg(measuredLeg{q: q})
	if got := n.PeerQuality(); got != q {
		t.Errorf("peer quality %+v, want %+v", got, q)
	}
	if p := q.LossPercent(); p != 1 {
		t.Errorf("loss %.2f%%, want 1%%", p)
	}
}

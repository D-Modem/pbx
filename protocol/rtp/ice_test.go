package rtp_test

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/pion/stun/v3"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// TestSessionICE sends a nominating check to a session that does not
// latch, and checks that the session answers it and sends its media to
// the address of the check.
func TestSessionICE(t *testing.T) {
	local, remote := ice.NewCredentials(), ice.NewCredentials()
	lo := netip.MustParseAddrPort("127.0.0.1:0")
	s, err := rtp.Listen(lo, rtp.SessionConfig{Format: media.G711u20, PT: 0, Checker: ice.New(local, remote),
		Remote: netip.MustParseAddrPort("192.0.2.1:9")}) // the address of the SDP; nothing listens there
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	peer, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(lo))
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { // the reader answers the checks
		for ctx.Err() == nil {
			if f, err := s.ReadFrame(ctx); err == nil {
				f.Release()
			}
		}
	}()
	req, _ := stun.Build(stun.TransactionID, stun.BindingRequest, stun.NewUsername(local.Ufrag+":"+remote.Ufrag),
		stun.RawAttribute{Type: stun.AttrUseCandidate}, stun.NewShortTermIntegrity(local.Pwd), stun.Fingerprint)
	peer.WriteToUDPAddrPort(req.Raw, s.LocalAddr())

	buf := make([]byte, 1500)
	peer.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := peer.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	res := &stun.Message{Raw: buf[:n]}
	if err := res.Decode(); err != nil || res.Type != stun.BindingSuccess || res.TransactionID != req.TransactionID {
		t.Fatalf("response %v %v", res, err)
	}
	// The media goes to the nominated address now. The check runs in
	// the reader, so try some times.
	for range 20 {
		s.WriteFrame(ctx, media.NewFrame(media.G711u20, 160))
		peer.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		if n, err := peer.Read(buf); err == nil && n == rtp.HeaderSize+160 {
			return
		}
	}
	t.Fatal("no media at the nominated address")
}

package sip

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/protocol/sdp"
)

// t38Attrs are the T.38 attributes of the test offers.
var t38Attrs = []string{"T38FaxVersion:0", "T38MaxBitRate:14400", "T38FaxRateManagement:transferredTCF", "T38FaxUdpEC:t38UDPRedundancy"}

// faxReinvite answers a re-INVITE to a test phone: 200 with a T.38
// stream on fax for a T.38 offer, else 488.
//
//   - contact: the Contact of the phone.
//   - fax: the UDPTL socket; nil refuses T.38.
func faxReinvite(t *testing.T, req *sip.Request, tx sip.ServerTransaction, contact sip.ContactHeader, fax *net.UDPConn) {
	offer, err := sdp.Parse(req.Body())
	if err != nil || offer.Image == nil || fax == nil {
		tx.Respond(sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil))
		return
	}
	addr := fax.LocalAddr().(*net.UDPAddr).AddrPort()
	ans := &sdp.Session{Origin: "far", ID: 1, Version: 2, Addr: addr,
		Image: &sdp.Image{Index: offer.Image.Index, Addr: addr, Attrs: offer.Image.Attrs}}
	for _, o := range offer.Other {
		ans.Other = append(ans.Other, o)
	}
	res := sip.NewResponseFromRequest(req, 200, "OK", ans.Marshal())
	res.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	res.AppendHeader(&contact)
	tx.Respond(res)
}

// udpSocket opens a UDP socket on the loopback address.
func udpSocket(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// faxOffer returns a T.38 offer for the socket c.
func faxOffer(c *net.UDPConn) *sdp.Session {
	addr := c.LocalAddr().(*net.UDPAddr).AddrPort()
	return &sdp.Session{Origin: "test", ID: 1, Version: 2, Addr: addr,
		Image: &sdp.Image{Addr: addr, Attrs: t38Attrs}}
}

// relay sends pkt from src to the address to and checks that dst gets
// want (pkt if want is nil). It returns the source address that dst
// sees.
func relay(t *testing.T, src, dst *net.UDPConn, to netip.AddrPort, pkt []byte, want ...byte) netip.AddrPort {
	t.Helper()
	if _, err := src.WriteToUDPAddrPort(pkt, to); err != nil {
		t.Fatal(err)
	}
	dst.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1500)
	n, from, err := dst.ReadFromUDPAddrPort(buf)
	if want == nil {
		want = pkt
	}
	if err != nil || !bytes.Equal(buf[:n], want) {
		t.Fatalf("got %x %v, want %x", buf[:n], err, want)
	}
	return from
}

// TestT38PassThrough changes a call between two phones to T.38 and
// checks that UDPTL packets go through D-PBX in two directions.
func TestT38PassThrough(t *testing.T) {
	faxB := udpSocket(t)
	dlgs := make(chan *sipgo.DialogServerSession, 1)
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, gotDlg: dlgs, fax: faxB})
	dlg, _, err := dataCall(t, ch, p1, "202", "a")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	<-dlgs

	faxA := udpSocket(t)
	code, ans := reinvite(t, dlg.Do, uri(ch, "dpbx"), faxOffer(faxA))
	if code != 200 || ans.Image == nil {
		t.Fatalf("got %d %+v, want 200 with T.38", code, ans)
	}
	if len(ans.Image.Attrs) != len(t38Attrs) {
		t.Errorf("answer attributes %v, want %v", ans.Image.Attrs, t38Attrs)
	}
	dlg.WriteRequest(sip.NewRequest(sip.ACK, uri(ch, "dpbx")))

	legAddr := relay(t, faxA, faxB, ans.Image.Addr, []byte{0, 0, 1, 2, 3})
	relay(t, faxB, faxA, legAddr, []byte{0, 1, 4, 5})
	relay(t, faxA, faxB, ans.Image.Addr, []byte{0, 2, 6})
}

// TestT38Refused checks that a re-INVITE to T.38 gets 488 when the other
// phone refuses T.38 or when T.38 is off, and that the call stays on
// audio.
func TestT38Refused(t *testing.T) {
	off := false
	for _, tc := range []struct {
		name string
		cfg  Config
	}{{"far end", Config{}}, {"off", Config{T38: &off}}} {
		t.Run(tc.name, func(t *testing.T) {
			ch, p1, _ := twoPhones(t, tc.cfg, &answerOpts{code: 200})
			dlg, m, err := dataCall(t, ch, p1, "202", "a")
			if err != nil {
				t.Fatal(err)
			}
			defer dlg.Bye(context.Background())
			if code, _ := reinvite(t, dlg.Do, uri(ch, "dpbx"), faxOffer(udpSocket(t))); code != 488 {
				t.Fatalf("got %d, want 488", code)
			}
			echoFrames(t, m, 5)
		})
	}
}

package sip

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/emiago/sipgo"

	"github.com/D-Modem/pbx/protocol/sdp"
)

// videoCall calls dest from phone p with an H.264 offer on the socket
// v, and returns the dialog and the answer.
func videoCall(t *testing.T, ch *Channel, p *phone, dest, password string, v *net.UDPConn) (*sipgo.DialogClientSession, *sdp.Session) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	audio := udpSocket(t)
	offer := &sdp.Session{Origin: "test", ID: 1, Addr: audio.LocalAddr().(*net.UDPAddr).AddrPort(), SendRecv: "sendrecv",
		Codecs: []sdp.Codec{sdp.PCMU, sdp.TelephoneEvent}, Ptime: 20 * time.Millisecond,
		Video: &sdp.Video{Index: 1, Addr: v.LocalAddr().(*net.UDPAddr).AddrPort(), Proto: "RTP/AVPF", RTCPMux: true,
			Codecs: []sdp.VideoCodec{{PT: 96, Name: "H264", Rate: 90000, Fmtp: "packetization-mode=1", FB: []string{"nack pli"}}}}}
	dlg, err := p.dialogs.Invite(ctx, uri(ch, dest), offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: p.user, Password: password}); err != nil {
		t.Fatal(err)
	}
	dlg.Ack(ctx)
	ans, err := sdp.Parse(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	return dlg, ans
}

// rtpPacket returns a video RTP packet with a payload type and a marker.
func rtpPacket(pt uint8, seq byte) []byte {
	p := make([]byte, 20)
	p[0], p[1], p[3] = 0x80, 0x80|pt, seq
	p[19] = seq
	return p
}

// TestVideoPassThrough calls from a video phone to another video phone
// that answers with another payload type, and checks the packets both
// ways.
func TestVideoPassThrough(t *testing.T) {
	far := udpSocket(t)
	dlgs := make(chan *sipgo.DialogServerSession, 1)
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, gotDlg: dlgs, video: far, videoPT: 102})
	near := udpSocket(t)
	dlg, ans := videoCall(t, ch, p1, "202", "a", near)
	defer dlg.Bye(context.Background())
	<-dlgs
	if ans.Video == nil || ans.Video.Addr.Port() == 0 || len(ans.Video.Codecs) != 1 || ans.Video.Codecs[0].PT != 96 {
		t.Fatalf("answer video %+v, want H.264 with PT 96", ans.Video)
	}
	if ans.Video.Codecs[0].Fmtp != "packetization-mode=1" {
		t.Errorf("fmtp %q", ans.Video.Codecs[0].Fmtp)
	}

	// 201 to 202: PT 96 becomes 102.
	legAddr := relayCheck(t, near, far, ans.Video.Addr, rtpPacket(96, 1), 0x80|102)
	// 202 to 201: PT 102 becomes 96.
	relayCheck(t, far, near, legAddr, rtpPacket(102, 2), 0x80|96)
	// RTCP goes with no change.
	rtcp := []byte{0x81, 206, 0, 2, 0, 0, 0, 1, 0, 0, 0, 2}
	relayCheck(t, far, near, legAddr, rtcp, 206)
}

// relayCheck sends pkt from src to the address to, and checks that dst
// gets it with byte 1 equal to b1. It returns the source that dst sees.
func relayCheck(t *testing.T, src, dst *net.UDPConn, to netip.AddrPort, pkt []byte, b1 byte) netip.AddrPort {
	t.Helper()
	want := append([]byte(nil), pkt...)
	want[1] = b1
	return relay(t, src, dst, to, pkt, want...)
}

// TestVideoRefused checks that a call to a phone with no video answers
// with the video refused, and that the audio works.
func TestVideoRefused(t *testing.T) {
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200})
	dlg, ans := videoCall(t, ch, p1, "202", "a", udpSocket(t))
	defer dlg.Bye(context.Background())
	if ans.Video != nil {
		t.Fatalf("answer has video %+v", ans.Video)
	}
	if len(ans.Other) != 1 || ans.Other[0].Media != "video" {
		t.Fatalf("answer m= lines %+v, want video refused", ans.Other)
	}
}

// TestVideoReinvite moves the video of the caller to a new socket with
// a re-INVITE, and checks that the video follows.
func TestVideoReinvite(t *testing.T) {
	far := udpSocket(t)
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, video: far})
	near := udpSocket(t)
	dlg, ans := videoCall(t, ch, p1, "202", "a", near)
	defer dlg.Bye(context.Background())
	legAddr := relayCheck(t, near, far, ans.Video.Addr, rtpPacket(96, 1), 0x80|96)

	moved := udpSocket(t)
	offer, _ := sdp.Parse(dlg.InviteRequest.Body())
	offer.Version = 2
	offer.Video.Addr = moved.LocalAddr().(*net.UDPAddr).AddrPort()
	code, ans2 := reinvite(t, dlg.Do, uri(ch, "dpbx"), offer)
	if code != 200 || ans2.Video == nil || ans2.Video.Addr != ans.Video.Addr {
		t.Fatalf("re-INVITE: %d %+v", code, ans2)
	}
	relayCheck(t, far, moved, legAddr, rtpPacket(96, 3), 0x80|96)
}

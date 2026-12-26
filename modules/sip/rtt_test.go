package sip

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/datachannel"
	"github.com/D-Modem/pbx/protocol/dtlssrtp"
	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/protocol/t140"
)

// udpPackets is a packet endpoint on a test socket. It sends to the
// last address that sent to it, or to the address that it starts
// with.
type udpPackets struct {
	c      *net.UDPConn
	remote atomic.Pointer[netip.AddrPort]
}

// newUDPPackets returns a packet endpoint on c that sends to remote.
func newUDPPackets(c *net.UDPConn, remote netip.AddrPort) *udpPackets {
	u := &udpPackets{c: c}
	u.remote.Store(&remote)
	return u
}

// ReadDatagram reads one packet and learns its source.
func (u *udpPackets) ReadDatagram(ctx context.Context, buf []byte) (int, error) {
	dl, ok := ctx.Deadline()
	if !ok {
		dl = time.Now().Add(5 * time.Second)
	}
	u.c.SetReadDeadline(dl)
	n, from, err := u.c.ReadFromUDPAddrPort(buf)
	if err == nil {
		u.remote.Store(&from)
	}
	return n, err
}

// WriteDatagram sends one packet to the remote address.
func (u *udpPackets) WriteDatagram(_ context.Context, pkt []byte) error {
	if r := *u.remote.Load(); r.IsValid() {
		_, err := u.c.WriteToUDPAddrPort(pkt, r)
		return err
	}
	return nil
}

// textCall calls dest from phone p with an offer that has real-time
// text on the socket x, and returns the dialog and the answer.
func textCall(t *testing.T, ch *Channel, p *phone, dest, password string, x *net.UDPConn) (*sipgo.DialogClientSession, *sdp.Session) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	audio := udpSocket(t)
	offer := &sdp.Session{Origin: "test", ID: 1, Addr: audio.LocalAddr().(*net.UDPAddr).AddrPort(), SendRecv: "sendrecv",
		Codecs: []sdp.Codec{sdp.PCMU, sdp.TelephoneEvent}, Ptime: 20 * time.Millisecond,
		Text: &sdp.Video{Media: "text", Index: 1, Addr: x.LocalAddr().(*net.UDPAddr).AddrPort(), Proto: sdp.AVP, Codecs: sdp.TextCodecs(98, 100)}}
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

// readText reads text from s until it has want, or fails after 5 s.
func readText(t *testing.T, s *t140.Stream, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var got strings.Builder
	for got.String() != want {
		text, err := s.ReadText(ctx)
		if err != nil {
			t.Fatalf("got %q, want %q: %v", got.String(), want, err)
		}
		got.WriteString(text)
	}
}

// TestRTTRelay calls from an RTT phone to another RTT phone that
// answers with other payload types, and checks the text both ways.
func TestRTTRelay(t *testing.T) {
	far := udpSocket(t)
	dlgs := make(chan *sipgo.DialogServerSession, 1)
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, gotDlg: dlgs, text: far})
	near := udpSocket(t)
	dlg, ans := textCall(t, ch, p1, "202", "a", near)
	defer dlg.Bye(context.Background())
	<-dlgs
	if ans.Text == nil || ans.Text.Addr.Port() == 0 {
		t.Fatalf("answer text %+v", ans.Text)
	}
	if pt, red, ok := ans.Text.TextPTs(); pt != 98 || red != 100 || !ok {
		t.Fatalf("answer payload types %d %d", pt, red)
	}
	fast := 20 * time.Millisecond
	a := t140.NewStream(newUDPPackets(near, ans.Text.Addr), t140.Config{PT: 98, RedPT: 100, Interval: fast})
	b := t140.NewStream(newUDPPackets(far, netip.AddrPort{}), t140.Config{PT: 99, RedPT: 101, Interval: fast})
	defer a.Close()
	defer b.Close()
	a.WriteText(context.Background(), "hello\u2028")
	readText(t, b, "hello\u2028")
	b.WriteText(context.Background(), "hi there")
	readText(t, a, "hi there")
}

// TestRTTRefused checks that a call to a phone with no text answers
// with the text refused.
func TestRTTRefused(t *testing.T) {
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200})
	dlg, ans := textCall(t, ch, p1, "202", "a", udpSocket(t))
	defer dlg.Bye(context.Background())
	if ans.Text != nil {
		t.Fatalf("answer has text %+v", ans.Text)
	}
	if len(ans.Other) != 1 || ans.Other[0].Media != "text" {
		t.Fatalf("answer m= lines %+v, want text refused", ans.Other)
	}
}

// TestRTTOff checks that the setting "rtt": false refuses the text and
// offers none.
func TestRTTOff(t *testing.T) {
	off := false
	ch, p1, _ := twoPhones(t, Config{RTT: &off}, &answerOpts{code: 200, text: udpSocket(t)})
	dlg, ans := textCall(t, ch, p1, "202", "a", udpSocket(t))
	defer dlg.Bye(context.Background())
	if ans.Text != nil {
		t.Fatalf("answer has text %+v", ans.Text)
	}
}

// TestRTTReinvite moves the text of the caller to a new socket with a
// re-INVITE, and checks that the text follows.
func TestRTTReinvite(t *testing.T) {
	far := udpSocket(t)
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, text: far})
	near := udpSocket(t)
	dlg, ans := textCall(t, ch, p1, "202", "a", near)
	defer dlg.Bye(context.Background())
	fast := 20 * time.Millisecond
	b := t140.NewStream(newUDPPackets(far, netip.AddrPort{}), t140.Config{PT: 99, RedPT: 101, Interval: fast})
	defer b.Close()
	a := t140.NewStream(newUDPPackets(near, ans.Text.Addr), t140.Config{PT: 98, RedPT: 100, Interval: fast})
	a.WriteText(context.Background(), "x")
	readText(t, b, "x")
	a.Close()

	moved := udpSocket(t)
	offer, _ := sdp.Parse(dlg.InviteRequest.Body())
	offer.Version = 2
	offer.Text.Addr = moved.LocalAddr().(*net.UDPAddr).AddrPort()
	code, ans2 := reinvite(t, dlg.Do, uri(ch, "dpbx"), offer)
	if code != 200 || ans2.Text == nil || ans2.Text.Addr != ans.Text.Addr {
		t.Fatalf("re-INVITE: %d %+v", code, ans2)
	}
	m := t140.NewStream(newUDPPackets(moved, ans.Text.Addr), t140.Config{PT: 98, RedPT: 100, Interval: fast})
	defer m.Close()
	b.WriteText(context.Background(), "moved")
	readText(t, m, "moved")
}

// TestRTTBrowser calls from a browser with a data channel to a phone
// with T.140 in RTP, and checks the text both ways.
func TestRTTBrowser(t *testing.T) {
	far := udpSocket(t)
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, text: far})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_, fp, _ := dtlssrtp.Certificate()
	creds := ice.NewCredentials()
	offer := offerFrom(m, "sendrecv")
	offer.Proto, offer.Fingerprint, offer.Setup = "UDP/TLS/RTP/SAVPF", fp, "actpass"
	offer.ICEUfrag, offer.ICEPwd, offer.RTCPMux = creds.Ufrag, creds.Pwd, true
	offer.MID, offer.Bundle = "0", true
	offer.Data = &sdp.Data{Index: 1, MID: "1", SCTPPort: 5000, MaxMessage: 262144}
	// One codec, so that the INVITE fits in one UDP packet of sipgo.
	offer.Codecs, offer.Ptime = []sdp.Codec{sdp.PCMU}, 0
	dlg, err := p1.dialogs.Invite(ctx, uri(ch, "202"), offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: "201", Password: "a"}); err != nil {
		t.Fatal(err)
	}
	dlg.Ack(ctx)
	ans, err := sdp.Parse(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	if ans.Data == nil || ans.Data.MID != "1" || !strings.Contains(string(dlg.InviteResponse.Body()), "a=group:BUNDLE 0 1\r\n") {
		t.Fatalf("answer:\n%s", dlg.InviteResponse.Body())
	}

	// The browser: DTLS on the audio socket, then SCTP.
	m.SetRemote(ans.Addr)
	cli := dtlssrtp.New(ans.Fingerprint, dtlssrtp.Client, m.WritePacket)
	m.SetCipher(cli)
	m.SetDTLS(cli)
	go func() {
		for {
			f, err := m.ReadFrame(ctx)
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	cli.Start(ans.Addr)
	browser := datachannel.Open(cli.AppConn())
	defer browser.Close()
	phone := t140.NewStream(newUDPPackets(far, netip.AddrPort{}), t140.Config{PT: 99, RedPT: 101, Interval: 20 * time.Millisecond})
	defer phone.Close()

	browser.WriteText(ctx, "from the browser")
	readText(t, phone, "from the browser")
	phone.WriteText(ctx, "from the phone")
	var got strings.Builder
	for got.String() != "from the phone" {
		s, err := browser.ReadText(ctx)
		if err != nil {
			t.Fatalf("browser got %q: %v", got.String(), err)
		}
		got.WriteString(s)
	}
}

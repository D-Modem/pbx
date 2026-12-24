package sip

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/dtlssrtp"
	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// TestDTLSCall calls the echo test as a WebRTC client does: an
// UDP/TLS/RTP/SAVPF offer with ICE, a fingerprint, BUNDLE and a video
// stream. It checks the answer, does the DTLS handshake and sends
// SRTP to the echo test.
func TestDTLSCall(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_, fp, err := dtlssrtp.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	creds := ice.NewCredentials()
	offer := offerFrom(m, "sendrecv")
	offer.Proto, offer.Fingerprint, offer.Setup = "UDP/TLS/RTP/SAVPF", fp, "actpass"
	offer.ICEUfrag, offer.ICEPwd, offer.RTCPMux = creds.Ufrag, creds.Pwd, true
	offer.MID, offer.Bundle = "0", true
	offer.Other = []sdp.Other{{Index: 1, Media: "video", Proto: "UDP/TLS/RTP/SAVPF", Fmt: "96 97", MID: "1"}}

	dlg, err := p.dialogs.Invite(ctx, uri(ch, "600"), offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: "201", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	dlg.Ack(ctx)
	body := string(dlg.InviteResponse.Body())
	ans, err := sdp.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if ans.Proto != "UDP/TLS/RTP/SAVPF" || ans.Setup != "passive" || ans.Fingerprint != fp || ans.MID != "0" || !ans.ICELite || len(ans.Crypto) != 0 {
		t.Fatalf("answer:\n%s", body)
	}
	if !strings.Contains(body, "a=group:BUNDLE 0\r\n") || !strings.Contains(body, "m=video 0 UDP/TLS/RTP/SAVPF 96 97\r\na=mid:1\r\n") ||
		strings.Index(body, "m=video") < strings.Index(body, "m=audio") {
		t.Fatalf("answer has no BUNDLE group or refused video after the audio:\n%s", body)
	}

	// The client: the DTLS handshake, then SRTP.
	m.SetRemote(ans.Addr)
	cli := dtlssrtp.New(ans.Fingerprint, dtlssrtp.Client, m.WritePacket)
	m.SetCipher(cli)
	m.SetDTLS(cli)
	frames := make(chan *media.Frame, 16)
	go func() {
		for {
			f, err := m.ReadFrame(ctx)
			if err != nil {
				close(frames)
				return
			}
			frames <- f
		}
	}()
	cli.Start(ans.Addr)
	select {
	case <-cli.Done():
		if err := cli.Err(); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("no DTLS handshake")
	}
	// Each frame goes again after 300 ms with no echo, because the echo
	// test can drop the first packets while the SRTP keys start. An
	// echo of an earlier copy is skipped.
	seq := 0
	for i := range 5 {
		want := byte(i + 1)
	frame:
		for try := 0; ; try++ {
			if try == 20 {
				t.Fatalf("no echo of frame %d", i)
			}
			f := media.NewFrame(media.G711u20, 160)
			f.Payload[0], f.Seq, f.Timestamp = want, uint16(seq), uint32(seq*160)
			seq++
			if err := m.WriteFrame(ctx, f); err != nil {
				t.Fatal(err)
			}
			wait := time.After(300 * time.Millisecond)
			for {
				select {
				case got, ok := <-frames:
					if !ok {
						t.Fatal("the session closed")
					}
					p := got.Payload[0]
					got.Release()
					switch {
					case p == want:
						break frame
					case p > want:
						t.Fatalf("frame %d: %#x", i, p)
					}
				case <-wait:
					continue frame
				}
			}
		}
	}
}

// TestDTLSRefused checks the SRTP setting with DTLS offers.
func TestDTLSRefused(t *testing.T) {
	_, fp, _ := dtlssrtp.Certificate()
	offer := &sdp.Session{Proto: "UDP/TLS/RTP/SAVPF", Fingerprint: fp}
	if err := checkOffer(srtpOff, offer); err == nil {
		t.Error("srtp off accepted DTLS")
	}
	if err := checkOffer(srtpRequired, offer); err != nil {
		t.Errorf("srtp required: %v", err)
	}
	offer.Fingerprint = "sha-1 AB:CD"
	if err := checkOffer(srtpOptional, offer); err == nil {
		t.Error("a SHA-1 fingerprint was accepted")
	}

	// A re-INVITE must keep the certificate.
	sess, _ := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	defer sess.Close()
	s := &stream{rtp: sess, codec: sdp.PCMU, remoteFP: fp,
		local: &sdp.Session{ID: 5, SendRecv: "sendrecv", Codecs: []sdp.Codec{sdp.PCMU}, Proto: "UDP/TLS/RTP/SAVPF", Fingerprint: fp, Setup: "passive"}}
	re := offerFrom(sess, "sendrecv")
	re.Proto, re.Fingerprint = "UDP/TLS/RTP/SAVPF", fp
	if _, err := s.reoffer(1, re); err != nil {
		t.Errorf("same certificate: %v", err)
	}
	re.Fingerprint = "sha-256 " + strings.Repeat("AB:", 31) + "AB"
	if _, err := s.reoffer(2, re); err == nil {
		t.Error("a new certificate was accepted")
	}
}

// TestBundledVideoCall calls a video phone from a browser. The browser
// sends its video on the transport of its audio, encrypted with
// DTLS-SRTP. The phone gets plain RTP video, and its video goes back to
// the browser on the same transport.
func TestBundledVideoCall(t *testing.T) {
	far := udpSocket(t)
	dlgs := make(chan *sipgo.DialogServerSession, 1)
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, gotDlg: dlgs, video: far, videoPT: 102})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_, fp, err := dtlssrtp.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	creds := ice.NewCredentials()
	offer := offerFrom(m, "sendrecv")
	offer.Proto, offer.Fingerprint, offer.Setup = "UDP/TLS/RTP/SAVPF", fp, "actpass"
	offer.ICEUfrag, offer.ICEPwd, offer.RTCPMux = creds.Ufrag, creds.Pwd, true
	offer.MID, offer.Bundle, offer.Codecs = "0", true, offer.Codecs[:1]
	// A short offer: a SIP request on UDP must fit in one packet.
	offer.Video = &sdp.Video{Index: 1, Addr: m.LocalAddr(), Proto: "UDP/TLS/RTP/SAVPF", RTCPMux: true, MID: "1", Bundled: true,
		Codecs: []sdp.VideoCodec{{PT: 96, Name: "H264", Rate: 90000}}}
	dlg, err := p1.dialogs.Invite(ctx, uri(ch, "202"), offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: "201", Password: "a"}); err != nil {
		t.Fatal(err)
	}
	dlg.Ack(ctx)
	<-dlgs
	body := string(dlg.InviteResponse.Body())
	ans, err := sdp.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "a=group:BUNDLE 0 1\r\n") || ans.Video == nil || ans.Video.Addr != ans.Addr || ans.Video.Proto != "UDP/TLS/RTP/SAVPF" {
		t.Fatalf("the answer has no bundled video:\n%s", body)
	}

	// The browser: the DTLS handshake, then video in the bundle.
	m.SetRemote(ans.Addr)
	cli := dtlssrtp.New(ans.Fingerprint, dtlssrtp.Client, m.WritePacket)
	m.SetCipher(cli)
	m.SetDTLS(cli)
	video := m.Bundle([]uint8{96})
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
	select {
	case <-cli.Done():
		if err := cli.Err(); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("no DTLS handshake")
	}

	// Browser to phone: PT 96 becomes 102, as plain RTP. The packet
	// goes again each 200 ms, because the bridge can drop the first
	// packets while it starts.
	buf := make([]byte, 1500)
	var n int
	var legAddr netip.AddrPort
	for try := 0; ; try++ {
		if err := video.WriteDatagram(ctx, rtpPacket(96, 1)); err != nil {
			t.Fatal(err)
		}
		far.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if n, legAddr, err = far.ReadFromUDPAddrPort(buf); err == nil || try == 25 {
			break
		}
	}
	if err != nil || n != 20 || buf[1] != 0x80|102 || buf[19] != 1 {
		t.Fatalf("the phone got %x %v", buf[:n], err)
	}
	// Phone to browser: PT 102 becomes 96, encrypted.
	if _, err := far.WriteToUDPAddrPort(rtpPacket(102, 2), legAddr); err != nil {
		t.Fatal(err)
	}
	n, err = video.ReadDatagram(ctx, buf)
	if err != nil || n != 20 || buf[1] != 0x80|96 || buf[19] != 2 {
		t.Fatalf("the browser got %x %v", buf[:n], err)
	}
}

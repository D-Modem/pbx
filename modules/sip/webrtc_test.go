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
	for i := range 5 {
		f := media.NewFrame(media.G711u20, 160)
		f.Payload[0], f.Seq, f.Timestamp = byte(i+1), uint16(i), uint32(i*160)
		if err := m.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, ok := <-frames
		if !ok {
			t.Fatal("the session closed")
		}
		if got.Payload[0] != byte(i+1) {
			t.Fatalf("frame %d: %#x", i, got.Payload[0])
		}
		got.Release()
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

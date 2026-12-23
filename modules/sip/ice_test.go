package sip

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/pion/stun/v3"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// TestICECall calls the echo test with an ICE offer that has no
// address in its c= line, only a candidate, as a WebRTC client sends.
// It checks the ICE-lite answer, the media to the candidate, and the
// answer to a connectivity check.
func TestICECall(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	creds := ice.NewCredentials()
	offer := offerFrom(m, "sendrecv")
	offer.Addr = netip.MustParseAddrPort("0.0.0.0:9")
	offer.ICEUfrag, offer.ICEPwd, offer.RTCPMux = creds.Ufrag, creds.Pwd, true
	offer.Candidates = []sdp.Candidate{{Foundation: "1", Priority: 100, Addr: m.LocalAddr(), Type: "host"}}

	dlg, err := p.dialogs.Invite(ctx, uri(ch, "600"), offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: "201", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	dlg.Ack(ctx)
	ans, err := sdp.Parse(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	if !ans.ICELite || len(ans.ICEUfrag) != 8 || len(ans.Candidates) != 1 || ans.Candidates[0].Addr != ans.Addr || !ans.RTCPMux {
		t.Fatalf("answer: %+v", ans)
	}
	m.SetRemote(ans.Addr)
	echoFrames(t, m, 5)

	// A connectivity check from another socket gets a response.
	c, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	req, _ := stun.Build(stun.TransactionID, stun.BindingRequest, stun.NewUsername(ans.ICEUfrag+":"+creds.Ufrag),
		stun.NewShortTermIntegrity(ans.ICEPwd), stun.Fingerprint)
	c.WriteToUDPAddrPort(req.Raw, ans.Addr)
	buf := make([]byte, 1500)
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	res := &stun.Message{Raw: buf[:n]}
	if err := res.Decode(); err != nil || res.Type != stun.BindingSuccess {
		t.Fatalf("response: %v %v", res, err)
	}
}

// TestICERestart checks the ICE part of a re-INVITE.
func TestICERestart(t *testing.T) {
	sess, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	local, remote := ice.NewCredentials(), ice.NewCredentials()
	s := &stream{rtp: sess, codec: sdp.PCMU, ice: ice.New(local, remote),
		local: &sdp.Session{ID: 5, SendRecv: "sendrecv", Addr: sess.LocalAddr(), Codecs: []sdp.Codec{sdp.PCMU}, ICELite: true, ICEUfrag: local.Ufrag, ICEPwd: local.Pwd}}
	offer := offerFrom(sess, "sendrecv")
	offer.Addr = netip.MustParseAddrPort("0.0.0.0:9") // not a hold with ICE
	offer.ICEUfrag, offer.ICEPwd = remote.Ufrag, remote.Pwd

	body, err := s.reoffer(1, offer)
	if err != nil {
		t.Fatal(err)
	}
	ans, _ := sdp.Parse(body)
	if ans.Version != 5 || ans.ICEUfrag != local.Ufrag || sess.Held() {
		t.Errorf("same credentials: version %d ufrag %s held %v", ans.Version, ans.ICEUfrag, sess.Held())
	}
	next := ice.NewCredentials()
	offer.ICEUfrag, offer.ICEPwd = next.Ufrag, next.Pwd
	if body, err = s.reoffer(2, offer); err != nil {
		t.Fatal(err)
	}
	ans, _ = sdp.Parse(body)
	if ans.Version != 6 || ans.ICEUfrag == local.Ufrag || s.ice.Remote() != next {
		t.Errorf("restart: version %d ufrag %s", ans.Version, ans.ICEUfrag)
	}
}

// TestICEOff checks that an offer with ICE gets no ICE in the answer
// with "ice": false, and that an ICE-lite offer gets none.
func TestICEOff(t *testing.T) {
	creds := ice.NewCredentials()
	offer := &sdp.Session{ICEUfrag: creds.Ufrag, ICEPwd: creds.Pwd}
	if a, _ := answerICE(false, offer); a != nil {
		t.Error("ICE with the setting off")
	}
	offer.ICELite = true
	if a, _ := answerICE(true, offer); a != nil {
		t.Error("ICE with a lite offer")
	}
	offer.ICELite, offer.ICEPwd = false, "short"
	if a, _ := answerICE(true, offer); a != nil {
		t.Error("ICE with a short password")
	}
}

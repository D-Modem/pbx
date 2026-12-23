package sip

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// reinvite sends a re-INVITE in a dialog and returns the status and
// the SDP of the answer.
//
//   - do: the Do method of the dialog.
//   - target: the request URI.
//   - offer: the new offer.
func reinvite(t *testing.T, do func(context.Context, *sip.Request) (*sip.Response, error), target sip.Uri, offer *sdp.Session) (int, *sdp.Session) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := sip.NewRequest(sip.INVITE, target)
	req.SetBody(offer.Marshal())
	req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	res, err := do(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		return res.StatusCode, nil
	}
	ans, err := sdp.Parse(res.Body())
	if err != nil {
		t.Fatal(err)
	}
	return 200, ans
}

// offerFrom returns a PCMU offer for a test media session.
func offerFrom(m *rtp.Session, dir string) *sdp.Session {
	return &sdp.Session{Origin: "test", ID: 1, Addr: m.LocalAddr(), SendRecv: dir,
		Codecs: []sdp.Codec{sdp.PCMU, sdp.TelephoneEvent}, Ptime: 20 * time.Millisecond}
}

// TestReinviteHoldAndMove puts an incoming call on hold, takes it off
// hold on a new RTP address and checks the echo on the new address.
func TestReinviteHoldAndMove(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201", nil)
	dlg, m, err := dataCall(t, ch, p, "600", "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	echoFrames(t, m, 5)
	first, _ := sdp.Parse(dlg.InviteResponse.Body())
	target := uri(ch, "dpbx")

	// Hold: the phone sends only, so D-PBX receives only.
	code, ans := reinvite(t, dlg.Do, target, offerFrom(m, "sendonly"))
	if code != 200 || ans.SendRecv != "recvonly" {
		t.Fatalf("hold: %d %+v, want 200 recvonly", code, ans)
	}
	if ans.Version != version(first)+1 {
		t.Errorf("hold: version %d, want %d", ans.Version, version(first)+1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	m.WriteFrame(ctx, media.NewFrame(m.Format(), 160))
	if f, err := m.ReadFrame(ctx); err == nil {
		f.Release()
		t.Fatal("D-PBX sent media while the call was on hold")
	}

	// Off hold on a new socket.
	m2, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	code, ans = reinvite(t, dlg.Do, target, offerFrom(m2, "sendrecv"))
	if code != 200 || ans.SendRecv != "sendrecv" {
		t.Fatalf("resume: %d %+v, want 200 sendrecv", code, ans)
	}
	m2.SetRemote(ans.Addr)
	echoFrames(t, m2, 5)
}

// TestReinviteCodecChange checks that a re-INVITE without the codec of
// the call gets 488 and that the call continues.
func TestReinviteCodecChange(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201", nil)
	dlg, m, err := dataCall(t, ch, p, "600", "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	offer := offerFrom(m, "sendrecv")
	offer.Codecs = []sdp.Codec{sdp.PCMA}
	if code, _ := reinvite(t, dlg.Do, uri(ch, "dpbx"), offer); code != 488 {
		t.Fatalf("got %d, want 488", code)
	}
	echoFrames(t, m, 5)
}

// TestReinviteNoDialog checks the answer to a re-INVITE for a dialog
// that does not exist.
func TestReinviteNoDialog(t *testing.T) {
	ch := startPBX(t, Config{})
	p := newPhone(t, "201", nil)
	req := sip.NewRequest(sip.INVITE, uri(ch, "600"))
	from := &sip.FromHeader{Address: sip.Uri{User: "201", Host: "127.0.0.1"}}
	from.Params.Add("tag", "a")
	to := &sip.ToHeader{Address: sip.Uri{User: "600", Host: "127.0.0.1"}}
	to.Params.Add("tag", "b")
	req.AppendHeader(from)
	req.AppendHeader(to)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := p.cli.Do(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 481 {
		t.Fatalf("got %d, want 481", res.StatusCode)
	}
}

// TestReinviteLeg sends a re-INVITE from the far end of an outgoing
// leg.
func TestReinviteLeg(t *testing.T) {
	dlgs := make(chan *sipgo.DialogServerSession, 1)
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, gotDlg: dlgs})
	dlg, m, err := dataCall(t, ch, p1, "202", "a")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	echoFrames(t, m, 5)
	far := <-dlgs
	code, ans := reinvite(t, far.Do, uri(ch, "dpbx"), offerFrom(m, "inactive"))
	if code != 200 || ans.SendRecv != "inactive" {
		t.Fatalf("got %d %+v, want 200 inactive", code, ans)
	}
	if len(ans.Codecs) == 0 || ans.Codecs[0].Name != "PCMU" {
		t.Errorf("answer codecs %v, want PCMU first", ans.Codecs)
	}
}

// TestStreamReoffer checks the offer and answer rules without SIP.
func TestStreamReoffer(t *testing.T) {
	sess, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	local := &sdp.Session{ID: 5, Addr: sess.LocalAddr(), Codecs: []sdp.Codec{sdp.PCMU}, SendRecv: "sendrecv"}
	s := &stream{cseq: 10, rtp: sess, codec: sdp.PCMU, local: local}
	offer := offerFrom(sess, "sendrecv")

	if _, err := s.reoffer(10, offer); err != errOldCSeq {
		t.Errorf("same CSeq: %v, want errOldCSeq", err)
	}
	body, err := s.reoffer(11, offer)
	if err != nil {
		t.Fatal(err)
	}
	if ans, _ := sdp.Parse(body); ans.Version != 5 {
		t.Errorf("no change: version %d, want 5", ans.Version)
	}
	body, err = s.reoffer(12, nil) // no SDP: the current SDP
	if err != nil || string(body) != string(local.Marshal()) {
		t.Errorf("no SDP: %v\n%s", err, body)
	}
	for _, tc := range []struct{ offer, answer string }{
		{"sendonly", "recvonly"}, {"recvonly", "sendonly"}, {"inactive", "inactive"}, {"sendrecv", "sendrecv"},
	} {
		if got := answerDirection(tc.offer); got != tc.answer {
			t.Errorf("answerDirection(%s) = %s, want %s", tc.offer, got, tc.answer)
		}
	}
}

// TestReofferHeld checks the hold state that a bridge reads for music
// on hold.
func TestReofferHeld(t *testing.T) {
	sess, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	st := &stream{rtp: sess, codec: sdp.PCMU, local: offerFrom(sess, "sendrecv")}
	for i, tc := range []struct {
		dir  string
		addr string
		held bool
	}{
		{"sendonly", "127.0.0.1:4000", true},
		{"sendrecv", "127.0.0.1:4000", false},
		{"inactive", "127.0.0.1:4000", true},
		{"recvonly", "127.0.0.1:4000", false},
		{"sendrecv", "0.0.0.0:4000", true},
		{"sendrecv", "127.0.0.1:4000", false},
	} {
		offer := &sdp.Session{Addr: netip.MustParseAddrPort(tc.addr), SendRecv: tc.dir, Codecs: []sdp.Codec{sdp.PCMU}}
		if _, err := st.reoffer(uint32(i+1), offer); err != nil {
			t.Fatal(err)
		}
		if sess.Held() != tc.held {
			t.Errorf("%s %s: held %v, want %v", tc.dir, tc.addr, sess.Held(), tc.held)
		}
	}
}

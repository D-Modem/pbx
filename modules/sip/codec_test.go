package sip

import (
	"context"
	"math"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/codec"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// codecCall calls dest from phone p with an offer of codecs, and
// returns the RTP session in the codec of the answer.
func codecCall(t *testing.T, ch *Channel, p *phone, dest, password string, codecs ...sdp.Codec) *rtp.Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	offer := &sdp.Session{Origin: "test", ID: 1, Addr: m.LocalAddr(), SendRecv: "sendrecv", Codecs: codecs, Ptime: 20 * time.Millisecond}
	dlg, err := p.dialogs.Invite(ctx, uri(ch, dest), offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dlg.Bye(context.Background()); dlg.Close() })
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: p.user, Password: password}); err != nil {
		t.Fatal(err)
	}
	dlg.Ack(ctx)
	answer, err := sdp.Parse(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	m.Configure(answer.Codecs[0].Format(20*time.Millisecond), answer.Codecs[0].PT, 0, 0, answer.Addr)
	return m
}

// TestWidebandBridge calls between two G.722 phones: the packets must
// pass with no conversion, bit for bit.
func TestWidebandBridge(t *testing.T) {
	ch, p1, _ := twoPhones(t, Config{Codecs: []string{"G722", "PCMU"}}, &answerOpts{code: 200, codecs: []sdp.Codec{sdp.G722, sdp.PCMU}})
	m := codecCall(t, ch, p1, "202", "a", sdp.G722, sdp.PCMU)
	if m.Format().Codec != media.CodecG722 {
		t.Fatalf("answer codec %v", m.Format().Codec)
	}
	echoFrames(t, m, 20)
}

// TestTranscodedBridge calls from a G.722 phone to a phone with G.711
// only. D-PBX converts in each direction; a tone must come back.
func TestTranscodedBridge(t *testing.T) {
	ch, p1, _ := twoPhones(t, Config{Codecs: []string{"G722", "PCMU"}}, &answerOpts{code: 200})
	m := codecCall(t, ch, p1, "202", "a", sdp.G722)
	if m.Format().Codec != media.CodecG722 {
		t.Fatalf("answer codec %v", m.Format().Codec)
	}
	k, _ := codec.Lookup(media.CodecG722)
	enc, _ := k.NewEncoder()
	dec, _ := k.NewDecoder()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var got []int16
	pcm := make([]int16, 160)
	for i := range 50 {
		for j := range pcm {
			pcm[j] = int16(8000 * math.Sin(2*math.Pi*440*float64(i*160+j)/8000))
		}
		f := media.NewFrame(m.Format(), 0)
		f.Payload, _ = enc.Encode(f.Payload, pcm)
		f.Seq, f.Timestamp = uint16(i), uint32(i*160)
		if err := m.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		back, err := m.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if len(back.Payload) != 160 {
			t.Fatalf("frame %d: %d bytes", i, len(back.Payload))
		}
		got, _ = dec.Decode(got, back.Payload)
		back.Release()
	}
	var sum float64
	for _, v := range got[len(got)/2:] {
		sum += float64(v) * float64(v)
	}
	if level := math.Sqrt(sum / float64(len(got)/2)); level < 2000 {
		t.Fatalf("tone level %.0f after two conversions, want about 5600", level)
	}
}

// TestOfferWideband checks the offer of an outgoing leg: the codecs of
// the caller that the configuration permits, then G.711.
func TestOfferWideband(t *testing.T) {
	g722 := sdp.G722.Format(0)
	prefer := []sdp.Codec{sdp.Opus, sdp.G722, sdp.PCMU}
	got := offerCodecs(module.DialOptions{Mode: media.ModeVoice, Formats: []media.Format{g722}}, prefer, false)
	if !slices.Equal(got, []sdp.Codec{sdp.G722, sdp.PCMU, sdp.TelephoneEvent}) {
		t.Errorf("voice: %v", got)
	}
	got = offerCodecs(module.DialOptions{Mode: media.ModeVoice, Formats: []media.Format{g722}}, []sdp.Codec{sdp.PCMA}, false)
	if !slices.Equal(got, []sdp.Codec{sdp.PCMA, sdp.TelephoneEvent}) {
		t.Errorf("G.722 not permitted: %v", got)
	}
	got = offerCodecs(module.DialOptions{Mode: media.ModeData}, prefer, false)
	if !slices.Equal(got, []sdp.Codec{sdp.Clearmode, sdp.PCMU, sdp.TelephoneEvent}) {
		t.Errorf("data: %v", got)
	}
}

// TestAutoAnswer checks the headers of an INVITE for paging.
func TestAutoAnswer(t *testing.T) {
	req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "201", Host: "10.0.0.5"})
	autoAnswer(req, "pbx.example")
	if h := req.GetHeader("Call-Info"); h == nil || h.Value() != "<sip:pbx.example>;answer-after=0" {
		t.Errorf("Call-Info: %v", h)
	}
	if h := req.GetHeader("Alert-Info"); h == nil || !strings.Contains(h.Value(), "info=alert-autoanswer") {
		t.Errorf("Alert-Info: %v", h)
	}
}

// TestRingHeaders checks the distinctive ring: the INVITE gets the
// Alert-Info of the call, and a page gets only the auto answer
// headers.
func TestRingHeaders(t *testing.T) {
	const alert = "<http://127.0.0.1/Bellcore-dr2>;info=Bellcore-dr2"
	req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "201", Host: "10.0.0.5"})
	ringHeaders(req, module.DialOptions{Alert: alert}, "pbx.example")
	if h := req.GetHeader("Alert-Info"); h == nil || h.Value() != alert {
		t.Errorf("Alert-Info: %v", h)
	}
	req = sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "201", Host: "10.0.0.5"})
	ringHeaders(req, module.DialOptions{Alert: alert, AutoAnswer: true}, "pbx.example")
	if hs := req.GetHeaders("Alert-Info"); len(hs) != 1 || !strings.Contains(hs[0].Value(), "alert-autoanswer") {
		t.Errorf("page Alert-Info: %v", hs)
	}
	req = sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "201", Host: "10.0.0.5"})
	ringHeaders(req, module.DialOptions{}, "pbx.example")
	if h := req.GetHeader("Alert-Info"); h != nil {
		t.Errorf("usual ring Alert-Info: %v", h)
	}
}

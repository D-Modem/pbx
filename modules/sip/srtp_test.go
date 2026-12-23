package sip

import (
	"bytes"
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/emiago/sipgo"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/protocol/srtp"
)

func TestCheckOffer(t *testing.T) {
	key := srtp.NewKey()
	plain := &sdp.Session{Proto: sdp.AVP}
	savp := &sdp.Session{Proto: sdp.SAVP, Crypto: []sdp.Crypto{{Tag: 1, Suite: srtp.AESCM128SHA1_80, Key: key}}}
	bestEffort := &sdp.Session{Proto: sdp.AVP, Crypto: savp.Crypto}
	unknown := &sdp.Session{Proto: sdp.SAVP, Crypto: []sdp.Crypto{{Tag: 1, Suite: "AEAD_AES_256_GCM", Key: key}}}
	for _, tc := range []struct {
		mode  string
		offer *sdp.Session
		ok    bool
	}{
		{srtpOff, plain, true}, {srtpOff, savp, false}, {srtpOff, bestEffort, true},
		{srtpOptional, plain, true}, {srtpOptional, savp, true}, {srtpOptional, bestEffort, true}, {srtpOptional, unknown, false},
		{srtpRequired, plain, false}, {srtpRequired, savp, true}, {srtpRequired, bestEffort, true}, {srtpRequired, unknown, false},
	} {
		if err := checkOffer(tc.mode, tc.offer); (err == nil) != tc.ok {
			t.Errorf("%s %+v: %v, want ok %v", tc.mode, tc.offer, err, tc.ok)
		}
	}
	if crypto, ciph, _ := answerSRTP(srtpOff, bestEffort); crypto != nil || ciph != nil {
		t.Error("srtp off answered with a key")
	}
	if err := checkSRTPMode("always"); err == nil {
		t.Error(`checkSRTPMode("always") is nil`)
	}
}

// TestOfferAnswerSRTP checks that the keys of an offer from D-PBX and
// of the answer make two ciphers that agree.
func TestOfferAnswerSRTP(t *testing.T) {
	if offerSRTP(srtpOptional) != nil {
		t.Error("optional offered SRTP")
	}
	offered := offerSRTP(srtpRequired)
	if len(offered) != len(srtp.Suites) {
		t.Fatalf("offered %d lines", len(offered))
	}
	// The far end selects the second suite.
	far := &sdp.Session{Proto: sdp.SAVP, Crypto: offered[1:]}
	local, farCiph, err := answerSRTP(srtpOptional, far)
	if err != nil || local.Tag != offered[1].Tag {
		t.Fatalf("answerSRTP: %+v %v", local, err)
	}
	chosen, ciph, err := answeredSRTP(offered, &sdp.Session{Proto: sdp.SAVP, Crypto: []sdp.Crypto{*local}})
	if err != nil || chosen.Tag != offered[1].Tag {
		t.Fatalf("answeredSRTP: %+v %v", chosen, err)
	}
	pkt := (&rtp.Packet{Seq: 1, SSRC: 9, Payload: []byte("hello")}).Append(nil)
	enc, _ := ciph.Encrypt(nil, pkt)
	if dec, err := farCiph.Decrypt(nil, enc); err != nil || !bytes.Equal(dec, pkt) {
		t.Fatalf("decrypt: %v", err)
	}
	if _, _, err := answeredSRTP(offered, &sdp.Session{}); err == nil {
		t.Error("a plain answer to an SRTP offer was accepted")
	}
}

// TestRekey checks the SRTP part of a re-INVITE.
func TestRekey(t *testing.T) {
	sess, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	remote := sdp.Crypto{Tag: 1, Suite: srtp.AESCM128SHA1_80, Key: srtp.NewKey()}
	local := sdp.Crypto{Tag: 1, Suite: srtp.AESCM128SHA1_80, Key: srtp.NewKey()}
	s := &stream{rtp: sess, codec: sdp.PCMU, remoteKey: remote.Key,
		local: &sdp.Session{ID: 5, Proto: sdp.SAVP, SendRecv: "sendrecv", Addr: sess.LocalAddr(), Codecs: []sdp.Codec{sdp.PCMU}, Crypto: []sdp.Crypto{local}}}
	offer := offerFrom(sess, "sendrecv")
	offer.Proto = sdp.SAVP

	if _, err := s.reoffer(1, offer); err == nil {
		t.Error("a re-INVITE without keys was accepted in an SRTP call")
	}
	offer.Crypto = []sdp.Crypto{remote}
	body, err := s.reoffer(2, offer)
	if err != nil {
		t.Fatal(err)
	}
	ans, _ := sdp.Parse(body)
	if ans.Version != 5 || len(ans.Crypto) != 1 || !bytes.Equal(ans.Crypto[0].Key, local.Key) {
		t.Errorf("same key: %+v, want the old key and version 5", ans)
	}
	offer.Crypto = []sdp.Crypto{{Tag: 2, Suite: srtp.AESCM128SHA1_80, Key: srtp.NewKey()}}
	body, err = s.reoffer(3, offer)
	if err != nil {
		t.Fatal(err)
	}
	ans, _ = sdp.Parse(body)
	if ans.Version != 6 || ans.Crypto[0].Tag != 2 || bytes.Equal(ans.Crypto[0].Key, local.Key) || !sess.Secure() {
		t.Errorf("new key: %+v, want a new key, tag 2 and version 6", ans)
	}

	// A plain call refuses an RTP/SAVP offer.
	p := &stream{rtp: sess, codec: sdp.PCMU, local: &sdp.Session{ID: 5, Codecs: []sdp.Codec{sdp.PCMU}}}
	if _, err := p.reoffer(1, offer); err == nil {
		t.Error("a plain call accepted RTP/SAVP")
	}
}

// srtpCall makes a call from a phone with an SRTP offer and returns
// the status code, and the media session if the call was answered.
func srtpCall(t *testing.T, ch *Channel, p *phone, proto string, keys bool) (int, *rtp.Session) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	offer := offerFrom(m, "sendrecv")
	offer.Proto = proto
	key := srtp.NewKey()
	if keys {
		offer.Crypto = []sdp.Crypto{{Tag: 7, Suite: srtp.AESCM128SHA1_32, Key: key}}
	}
	dlg, err := p.dialogs.Invite(ctx, uri(ch, "600"), offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dlg.Bye(context.Background()) })
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: p.user, Password: "secret"}); err != nil {
		if e, ok := err.(*sipgo.ErrDialogResponse); ok {
			return e.Res.StatusCode, nil
		}
		t.Fatal(err)
	}
	dlg.Ack(ctx)
	ans, err := sdp.Parse(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	if keys {
		if ans.Proto != proto || len(ans.Crypto) != 1 || ans.Crypto[0].Tag != 7 {
			t.Fatalf("answer %s %+v, want %s with tag 7", ans.Proto, ans.Crypto, proto)
		}
		ciph, err := srtp.New(srtp.AESCM128SHA1_32, key, ans.Crypto[0].Key)
		if err != nil {
			t.Fatal(err)
		}
		m.SetCipher(ciph)
	} else if ans.Secure() {
		t.Fatalf("answer to a plain offer is secure: %+v", ans)
	}
	m.SetRemote(ans.Addr)
	return 200, m
}

// TestSRTPCall makes SRTP calls to the echo test and checks the SRTP
// settings.
func TestSRTPCall(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201", nil)
	for _, proto := range []string{sdp.SAVP, sdp.AVP} {
		code, m := srtpCall(t, ch, p, proto, true)
		if code != 200 {
			t.Fatalf("%s: %d, want 200", proto, code)
		}
		echoFrames(t, m, 5)
	}

	req := startPBX(t, Config{Users: map[string]string{"201": "secret"}, SRTP: srtpRequired})
	if code, _ := srtpCall(t, req, newPhone(t, "201", nil), sdp.AVP, false); code != 488 {
		t.Errorf("required, plain offer: %d, want 488", code)
	}
	off := startPBX(t, Config{Users: map[string]string{"201": "secret"}, SRTP: srtpOff})
	if code, _ := srtpCall(t, off, newPhone(t, "201", nil), sdp.SAVP, true); code != 488 {
		t.Errorf("off, RTP/SAVP offer: %d, want 488", code)
	}
}

// TestDialTrunkSRTP calls out on a trunk that requires SRTP, from a
// phone with plain RTP.
func TestDialTrunkSRTP(t *testing.T) {
	for _, plain := range []bool{false, true} {
		got := make(chan bool, 1)
		provider := newPhone(t, "itsp", &answerOpts{code: 200, noSRTP: plain, gotSRTP: got})
		cfg := trunkConfig(provider)
		tc := cfg.Trunks["itsp"]
		tc.SRTP = srtpRequired
		cfg.Trunks["itsp"] = tc
		ch, p1, _ := twoPhones(t, cfg, nil)

		_, m, err := dataCall(t, ch, p1, "15552234567", "a")
		if secure := <-got; secure == plain {
			t.Fatalf("plain %v: the provider answered with SRTP %v", plain, secure)
		}
		if plain {
			if err == nil {
				t.Error("a plain answer on an SRTP trunk was accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if m.Secure() {
			t.Error("the phone leg is secure")
		}
		echoFrames(t, m, 10)
	}
}

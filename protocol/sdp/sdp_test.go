package sdp

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// offer is an SDP like the one a Cisco VG204 sends: two G.711 laws,
// telephone-event and a ptime.
const offer = "v=0\r\n" +
	"o=CiscoSystemsSIP-GW-UserAgent 4434 7524 IN IP4 192.0.2.10\r\n" +
	"s=SIP Call\r\n" +
	"c=IN IP4 192.0.2.10\r\n" +
	"t=0 0\r\n" +
	"m=audio 17154 RTP/AVP 0 8 101\r\n" +
	"c=IN IP4 192.0.2.11\r\n" +
	"a=rtpmap:0 PCMU/8000\r\n" +
	"a=rtpmap:8 PCMA/8000\r\n" +
	"a=rtpmap:101 telephone-event/8000\r\n" +
	"a=fmtp:101 0-16\r\n" +
	"a=ptime:20\r\n" +
	"m=video 0 RTP/AVP 96\r\n"

func TestParse(t *testing.T) {
	s, err := Parse([]byte(offer))
	if err != nil {
		t.Fatal(err)
	}
	if s.Addr != netip.MustParseAddrPort("192.0.2.11:17154") {
		t.Errorf("Addr = %v (the media c= line wins)", s.Addr)
	}
	if want := []Codec{PCMU, PCMA, TelephoneEvent}; !slices.Equal(s.Codecs, want) {
		t.Errorf("Codecs = %v, want %v", s.Codecs, want)
	}
	if s.Ptime != 20*time.Millisecond || s.SendRecv != "sendrecv" || s.ID != 4434 || s.Version != 7524 {
		t.Errorf("Ptime=%v SendRecv=%q ID=%d Version=%d", s.Ptime, s.SendRecv, s.ID, s.Version)
	}
	if _, err := Parse([]byte("v=0\r\nm=video 5000 RTP/AVP 96\r\n")); err == nil {
		t.Error("no audio: no error")
	}
}

// TestAnswer checks that a data-mode answer keeps one law only.
func TestAnswer(t *testing.T) {
	s, _ := Parse([]byte(offer))
	got, err := Answer(s, []Codec{PCMA})
	if err != nil || !slices.Equal(got, []Codec{PCMA, TelephoneEvent}) {
		t.Fatalf("Answer = %v, %v", got, err)
	}
	if _, err := Answer(s, []Codec{Clearmode}); err == nil {
		t.Fatal("no common codec: no error")
	}

	// A browser offers telephone-event at 48000 (for Opus) first.
	te48 := Codec{PT: 110, Name: "telephone-event", Rate: 48000}
	te8 := Codec{PT: 126, Name: "telephone-event", Rate: 8000}
	browser := &Session{Codecs: []Codec{Opus, PCMU, te48, te8}}
	if got, _ := Answer(browser, []Codec{PCMU}); !slices.Equal(got, []Codec{PCMU, te8}) {
		t.Errorf("PCMU: %v, want telephone-event at 8000", got)
	}
	if got, _ := Answer(browser, []Codec{Opus}); !slices.Equal(got, []Codec{Opus, te48}) {
		t.Errorf("Opus: %v, want telephone-event at 48000", got)
	}
}

// TestAnswerCN checks comfort noise in the answer: only when prefer has
// it and the offer has it, and never as the media codec.
func TestAnswerCN(t *testing.T) {
	cnOffer := strings.Replace(offer, "RTP/AVP 0 8 101", "RTP/AVP 0 8 101 13", 1)
	s, err := Parse([]byte(cnOffer))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Answer(s, []Codec{PCMA, CN}); err != nil || !slices.Equal(got, []Codec{PCMA, TelephoneEvent, CN}) {
		t.Errorf("voice answer = %v, %v", got, err)
	}
	if got, _ := Answer(s, []Codec{PCMA}); slices.Contains(got, CN) {
		t.Errorf("CN without CN in prefer: %v", got)
	}
	// An offer of CN only has no common media codec.
	only, _ := Parse([]byte(strings.Replace(offer, "RTP/AVP 0 8 101", "RTP/AVP 13", 1)))
	if got, err := Answer(only, []Codec{CN, PCMU}); err == nil {
		t.Errorf("CN as the media codec: %v", got)
	}
	plain, _ := Parse([]byte(offer))
	if got, _ := Answer(plain, []Codec{PCMU, CN}); slices.Contains(got, CN) {
		t.Errorf("CN that the offer does not have: %v", got)
	}
}

// TestMarshalParse writes an SDP and reads it back.
func TestMarshalParse(t *testing.T) {
	in := &Session{ID: 7, Addr: netip.MustParseAddrPort("[2001:db8::5]:40000"), Codecs: []Codec{PCMU, TelephoneEvent}, Ptime: 20 * time.Millisecond}
	out, err := Parse(in.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	if out.Addr != in.Addr || !slices.Equal(out.Codecs, in.Codecs) || out.Ptime != in.Ptime || out.Version != in.ID {
		t.Fatalf("got %+v\nfrom %s", out, in.Marshal())
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(offer))
	f.Fuzz(func(t *testing.T, b []byte) { Parse(b) })
}

func TestCrypto(t *testing.T) {
	key := "WVNfX19zZW1jdGwgKCkgewkyMjA7fQp9CnVubGVz" // 30 bytes
	body := "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\nt=0 0\r\n" +
		"m=audio 4000 RTP/SAVP 0\r\n" +
		"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:" + key + "|2^20|1:4\r\n" + // an MKI: not usable
		"a=crypto:2 AES_CM_128_HMAC_SHA1_80 inline:" + key + " UNENCRYPTED_SRTP\r\n" + // a session parameter
		"a=crypto:3 AES_CM_128_HMAC_SHA1_32 inline:" + key + "|2^31\r\n" +
		"a=crypto:4 AES_CM_128_HMAC_SHA1_80 inline:" + key + "\r\n"
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if s.Proto != SAVP || !s.Secure() {
		t.Errorf("proto %q, want %s", s.Proto, SAVP)
	}
	if len(s.Crypto) != 2 || s.Crypto[0].Tag != 3 || s.Crypto[1].Tag != 4 || len(s.Crypto[0].Key) != 30 {
		t.Fatalf("crypto %+v, want tags 3 and 4 with 30-byte keys", s.Crypto)
	}
	again, err := Parse(s.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	if again.Proto != SAVP || len(again.Crypto) != 2 || string(again.Crypto[1].Key) != string(s.Crypto[1].Key) ||
		again.Crypto[0].Suite != "AES_CM_128_HMAC_SHA1_32" {
		t.Errorf("after Marshal: %+v", again)
	}
	plain, _ := Parse([]byte("v=0\r\nc=IN IP4 192.0.2.1\r\nm=audio 4000 RTP/AVP 0\r\n"))
	if plain.Secure() || !strings.Contains(string(plain.Marshal()), "RTP/AVP 0") {
		t.Errorf("plain: %+v", plain)
	}
}

func TestICE(t *testing.T) {
	body := "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nc=IN IP4 0.0.0.0\r\nt=0 0\r\n" +
		"a=ice-ufrag:abcd\r\na=ice-pwd:0123456789012345678901\r\n" +
		"m=audio 9 UDP/TLS/RTP/SAVPF 0\r\na=rtcp-mux\r\n" +
		"a=candidate:1 1 udp 2130706431 192.0.2.5 50000 typ host generation 0\r\n" +
		"a=candidate:2 2 udp 2130706430 192.0.2.5 50001 typ host\r\n" + // RTCP: skipped
		"a=candidate:3 1 tcp 1518280447 192.0.2.5 9 typ host tcptype active\r\n" + // TCP: skipped
		"a=candidate:4 1 udp 2130706431 abc.local 50000 typ host\r\n" + // mDNS: skipped
		"a=candidate:5 1 udp 1694498815 203.0.113.9 61000 typ srflx raddr 192.0.2.5 rport 50000\r\n"
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if s.ICEUfrag != "abcd" || s.ICEPwd != "0123456789012345678901" || !s.RTCPMux || s.ICELite {
		t.Errorf("ICE %q %q mux %v lite %v", s.ICEUfrag, s.ICEPwd, s.RTCPMux, s.ICELite)
	}
	if len(s.Candidates) != 2 || s.Candidates[1].Type != "srflx" || s.Candidates[1].Addr.String() != "203.0.113.9:61000" {
		t.Fatalf("candidates %+v", s.Candidates)
	}

	out := &Session{Addr: s.Candidates[0].Addr, Codecs: []Codec{PCMU}, ICELite: true, ICEUfrag: "wxyz", ICEPwd: "abcdefghijklmnopqrstuv",
		Candidates: []Candidate{{Foundation: "1", Priority: HostPriority(), Addr: s.Candidates[0].Addr, Type: "host"}}, RTCPMux: true}
	text := string(out.Marshal())
	if HostPriority() != 2130706431 || !strings.Contains(text, "a=candidate:1 1 UDP 2130706431 192.0.2.5 50000 typ host\r\n") {
		t.Errorf("marshal:\n%s", text)
	}
	if strings.Index(text, "a=ice-lite") > strings.Index(text, "m=audio") {
		t.Error("a=ice-lite is not a session attribute")
	}
	again, _ := Parse([]byte(text))
	if !again.ICELite || again.ICEUfrag != "wxyz" || len(again.Candidates) != 1 || !again.RTCPMux {
		t.Errorf("after Marshal: %+v", again)
	}
}

func TestOtherMediaAndDTLS(t *testing.T) {
	body := "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 1 0\r\n" +
		"m=video 5000 UDP/TLS/RTP/SAVPF 96\r\nc=IN IP4 198.51.100.1\r\na=mid:1\r\na=rtpmap:96 VP8/90000\r\na=ice-ufrag:video\r\n" +
		"m=audio 4000 UDP/TLS/RTP/SAVPF 0\r\nc=IN IP4 192.0.2.1\r\na=mid:0\r\na=setup:actpass\r\n" +
		"a=fingerprint:sha-256 AB:CD\r\n" +
		"m=application 6000 UDP/DTLS/SCTP webrtc-datachannel\r\na=mid:2\r\n"
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if !s.DTLS() || s.Setup != "actpass" || s.MID != "0" || !s.Bundle || s.Index != 1 || s.ICEUfrag != "" || s.Addr.String() != "192.0.2.1:4000" {
		t.Fatalf("parse: %+v", s)
	}
	if len(s.Other) != 2 || s.Other[0].MID != "1" || s.Other[0].Index != 0 || s.Other[1].Media != "application" || s.Other[1].Fmt != "webrtc-datachannel" {
		t.Fatalf("other: %+v", s.Other)
	}
	if s.Video == nil || s.Video.MID != "1" || s.Video.Proto != "UDP/TLS/RTP/SAVPF" {
		t.Fatalf("the video of a browser: %+v", s.Video)
	}
	s.Video, s.Data = nil, nil // an answer that refuses the video and the data channels
	out := string(s.Marshal())
	v, a, d := strings.Index(out, "m=video 0 UDP/TLS/RTP/SAVPF 96\r\na=mid:1\r\n"), strings.Index(out, "m=audio 4000"), strings.Index(out, "m=application 0 UDP/DTLS/SCTP webrtc-datachannel\r\na=mid:2")
	if v < 0 || a < v || d < a {
		t.Fatalf("the m= lines are not in the order of the offer:\n%s", out)
	}
}

func TestT38(t *testing.T) {
	body := "v=0\r\no=- 1 2 IN IP4 192.0.2.9\r\ns=-\r\nc=IN IP4 192.0.2.9\r\nt=0 0\r\n" +
		"m=audio 0 RTP/AVP 0\r\n" +
		"m=image 4002 udptl t38\r\nc=IN IP4 192.0.2.10\r\na=T38FaxVersion:0\r\na=T38MaxBitRate:14400\r\n" +
		"a=T38FaxRateManagement:transferredTCF\r\na=T38FaxUdpEC:t38UDPRedundancy\r\na=T38FaxFillBitRemoval\r\na=sendrecv\r\n"
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if s.Image == nil || s.Image.Addr.String() != "192.0.2.10:4002" || s.Image.Index != 1 || len(s.Image.Attrs) != 5 {
		t.Fatalf("image %+v", s.Image)
	}
	if len(s.Codecs) != 0 || len(s.Other) != 1 || s.Other[0].Media != "audio" {
		t.Fatalf("audio %+v other %+v", s.Codecs, s.Other)
	}
	out := string(s.Marshal())
	a, i := strings.Index(out, "m=audio 0 RTP/AVP 0\r\n"), strings.Index(out, "m=image 4002 udptl t38\r\na=T38FaxVersion:0\r\n")
	if a < 0 || i < a || !strings.Contains(out, "a=T38FaxFillBitRemoval\r\n") {
		t.Fatalf("marshal:\n%s", out)
	}
	if _, err := Parse([]byte("v=0\r\nc=IN IP4 192.0.2.9\r\nm=video 4000 RTP/AVP 96\r\n")); err == nil {
		t.Error("an SDP with no audio and no T.38 was accepted")
	}
}

// TestVideo parses a video stream, writes it in an answer, and checks
// that an answer with no Video refuses it.
func TestVideo(t *testing.T) {
	in := "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\nt=0 0\r\n" +
		"m=audio 4000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n" +
		"m=video 4002 RTP/AVPF 96 97\r\nc=IN IP4 192.0.2.9\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42e01f;packetization-mode=1\r\n" +
		"a=rtcp-fb:96 nack pli\r\na=rtcp-fb:96 ccm fir\r\na=rtpmap:97 VP8/90000\r\na=sendrecv\r\na=rtcp-mux\r\n"
	s, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	v := s.Video
	if v == nil || v.Index != 1 || v.Addr.String() != "192.0.2.9:4002" || len(v.Codecs) != 2 || !v.RTCPMux {
		t.Fatalf("video %+v", v)
	}
	if c := v.Codecs[0]; c.Name != "H264" || c.Rate != 90000 || c.Fmtp != "profile-level-id=42e01f;packetization-mode=1" || len(c.FB) != 2 {
		t.Fatalf("codec %+v", c)
	}
	if len(s.Other) != 1 || s.Other[0].Media != "video" {
		t.Fatalf("other %+v", s.Other)
	}

	// An answer that refuses the video.
	ans := &Session{ID: 2, Addr: netip.MustParseAddrPort("198.51.100.1:5000"), Codecs: []Codec{PCMU}, Other: s.Other}
	if out := string(ans.Marshal()); !strings.Contains(out, "m=video 0 RTP/AVPF 96 97\r\n") {
		t.Fatalf("refusal missing:\n%s", out)
	}
	// An answer that accepts it.
	ans.Video = &Video{Index: 1, Addr: netip.MustParseAddrPort("198.51.100.1:5002"), Proto: v.Proto, Codecs: v.Codecs[:1], RTCPMux: true}
	out := string(ans.Marshal())
	if strings.Contains(out, "m=video 0") || !strings.Contains(out, "m=video 5002 RTP/AVPF 96\r\n") {
		t.Fatalf("accepted video missing:\n%s", out)
	}
	back, err := Parse([]byte(out))
	if err != nil || back.Video == nil || back.Video.Codecs[0].Fmtp != v.Codecs[0].Fmtp || len(back.Video.Codecs[0].FB) != 2 {
		t.Fatalf("round trip %+v %v", back.Video, err)
	}
}

// TestBundledVideo checks the answer to a browser that accepts its
// video on the transport of the audio: the BUNDLE group has both MIDs,
// and the video section repeats the ICE and DTLS attributes.
func TestBundledVideo(t *testing.T) {
	ans := &Session{Addr: netip.MustParseAddrPort("192.0.2.1:4000"), Codecs: []Codec{Opus}, Proto: "UDP/TLS/RTP/SAVPF",
		ICELite: true, ICEUfrag: "wxyz", ICEPwd: "abcdefghijklmnopqrstuv", RTCPMux: true, MID: "0", Bundle: true,
		Fingerprint: "sha-256 AB:CD", Setup: "passive", Index: 0,
		Video: &Video{Index: 1, Addr: netip.MustParseAddrPort("192.0.2.1:4000"), Proto: "UDP/TLS/RTP/SAVPF",
			Codecs: []VideoCodec{{PT: 96, Name: "VP8", Rate: 90000, FB: []string{"nack pli"}}}, RTCPMux: true, MID: "1", Bundled: true}}
	out := string(ans.Marshal())
	for _, want := range []string{"a=group:BUNDLE 0 1\r\n", "m=video 4000 UDP/TLS/RTP/SAVPF 96\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	video := out[strings.Index(out, "m=video"):]
	for _, want := range []string{"a=mid:1\r\n", "a=ice-ufrag:wxyz\r\n", "a=fingerprint:sha-256 AB:CD\r\na=setup:passive\r\n", "a=rtcp-fb:96 nack pli\r\n"} {
		if !strings.Contains(video, want) {
			t.Errorf("the video section has no %q:\n%s", want, video)
		}
	}
	again, err := Parse([]byte(out))
	if err != nil || again.Video == nil || again.Video.MID != "1" || again.Video.Addr.Port() != 4000 {
		t.Fatalf("parse again: %v %+v", err, again.Video)
	}
}

// gridOffer is an offer of the meeting page of a browser: audio, the
// camera, a shared screen and two tiles, all in one BUNDLE group.
const gridOffer = "v=0\r\no=- 1 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0 1 2 3 4\r\n" +
	"m=audio 9 UDP/TLS/RTP/SAVPF 111\r\nc=IN IP4 192.0.2.9\r\na=mid:0\r\na=rtcp-mux\r\na=rtpmap:111 opus/48000/2\r\n" +
	"m=video 9 UDP/TLS/RTP/SAVPF 96\r\nc=IN IP4 192.0.2.9\r\na=mid:1\r\na=sendrecv\r\na=rtcp-mux\r\na=rtpmap:96 VP8/90000\r\na=ssrc:11 cname:x\r\na=ssrc:11 msid:a b\r\n" +
	"m=video 0 UDP/TLS/RTP/SAVPF 96\r\nc=IN IP4 192.0.2.9\r\na=bundle-only\r\na=mid:2\r\na=sendonly\r\na=rtcp-mux\r\na=rtpmap:96 VP8/90000\r\na=ssrc-group:FID 22 23\r\na=ssrc:22 cname:x\r\na=ssrc:23 cname:x\r\n" +
	"m=video 0 UDP/TLS/RTP/SAVPF 96\r\nc=IN IP4 192.0.2.9\r\na=bundle-only\r\na=mid:3\r\na=recvonly\r\na=rtcp-mux\r\na=rtpmap:96 VP8/90000\r\n" +
	"m=video 0 UDP/TLS/RTP/SAVPF 96\r\nc=IN IP4 192.0.2.9\r\na=mid:4\r\na=recvonly\r\na=rtcp-mux\r\na=rtpmap:96 VP8/90000\r\n"

// TestMoreVideo checks the extra video streams of a browser: Parse
// keeps the streams with a=bundle-only and their SSRCs, and drops a
// stream with port 0 and no a=bundle-only. An answer that accepts two
// of them puts their MIDs in the BUNDLE group and gives the SSRC of
// each stream that it sends.
func TestMoreVideo(t *testing.T) {
	s, err := Parse([]byte(gridOffer))
	if err != nil {
		t.Fatal(err)
	}
	if s.Video == nil || s.Video.MID != "1" || !slices.Equal(s.Video.SSRCs, []uint32{11}) {
		t.Fatalf("camera: %+v", s.Video)
	}
	if len(s.More) != 2 {
		t.Fatalf("%d more streams, want 2", len(s.More))
	}
	screen, tile := s.More[0], s.More[1]
	if screen.MID != "2" || screen.SendRecv != "sendonly" || !screen.BundleOnly || !slices.Equal(screen.SSRCs, []uint32{22, 23}) {
		t.Errorf("screen: %+v", screen)
	}
	if tile.MID != "3" || tile.SendRecv != "recvonly" || len(tile.SSRCs) != 0 {
		t.Errorf("tile: %+v", tile)
	}

	addr := netip.MustParseAddrPort("192.0.2.1:4000")
	codecs := []VideoCodec{{PT: 96, Name: "VP8", Rate: 90000}}
	ans := &Session{Addr: addr, Codecs: []Codec{Opus}, Proto: "UDP/TLS/RTP/SAVPF", MID: "0", Bundle: true, RTCPMux: true, Other: s.Other,
		Video: &Video{Index: 1, Addr: addr, Proto: s.Video.Proto, Codecs: codecs, MID: "1", RTCPMux: true, Bundled: true, SSRCs: []uint32{100}},
		More: []*Video{
			{Index: 2, Addr: addr, Proto: s.Video.Proto, Codecs: codecs, MID: "2", SendRecv: "recvonly", RTCPMux: true, Bundled: true},
			{Index: 3, Addr: addr, Proto: s.Video.Proto, Codecs: codecs, MID: "3", SendRecv: "sendonly", RTCPMux: true, Bundled: true, SSRCs: []uint32{101}},
		}}
	out := string(ans.Marshal())
	for _, want := range []string{"a=group:BUNDLE 0 1 2 3\r\n", "a=ssrc:100 cname:dpbx\r\n", "a=ssrc:101 cname:dpbx\r\n", "m=video 0 UDP/TLS/RTP/SAVPF 96\r\na=mid:4\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "m=video 4000 "); n != 3 {
		t.Errorf("%d accepted video streams, want 3:\n%s", n, out)
	}
}

// TestText checks a real-time text stream (RFC 4103): the parse of an
// offer with video and text, the payload types, and an answer that
// accepts the text.
func TestText(t *testing.T) {
	in := "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\nt=0 0\r\n" +
		"m=audio 4000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n" +
		"m=video 4002 RTP/AVP 96\r\nc=IN IP4 192.0.2.9\r\na=rtpmap:96 H264/90000\r\n" +
		"m=text 4004 RTP/AVP 100 98\r\na=rtpmap:100 red/1000\r\na=fmtp:100 98/98/98\r\na=rtpmap:98 t140/1000\r\n"
	s, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if s.Video == nil || s.Video.Addr.String() != "192.0.2.9:4002" {
		t.Fatalf("video %+v", s.Video)
	}
	x := s.Text
	if x == nil || x.Media != "text" || x.Index != 2 || x.Addr.String() != "192.0.2.1:4004" {
		t.Fatalf("text %+v", x)
	}
	if pt, red, ok := x.TextPTs(); pt != 98 || red != 100 || !ok {
		t.Fatalf("payload types %d %d %v", pt, red, ok)
	}
	if len(s.Other) != 2 {
		t.Fatalf("other %+v", s.Other)
	}

	ans := &Session{ID: 2, Addr: netip.MustParseAddrPort("198.51.100.1:5000"), Codecs: []Codec{PCMU}, Other: s.Other}
	ans.Text = &Video{Media: "text", Index: 2, Addr: netip.MustParseAddrPort("198.51.100.1:5004"), Proto: AVP, Codecs: TextCodecs(98, 100)}
	out := string(ans.Marshal())
	for _, want := range []string{"m=video 0 RTP/AVP 96\r\n", "m=text 5004 RTP/AVP 100 98\r\n", "a=fmtp:100 98/98/98\r\n", "a=rtpmap:98 t140/1000\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if i, j := strings.Index(out, "m=video"), strings.Index(out, "m=text"); i > j {
		t.Errorf("m= lines out of order:\n%s", out)
	}
	back, err := Parse([]byte(out))
	if err != nil || back.Text == nil || back.Video != nil {
		t.Fatalf("round trip %+v %v", back, err)
	}

	// A text stream with no redundancy, and one with no T.140.
	plain := &Video{Codecs: TextCodecs(99, 0)}
	if pt, red, ok := plain.TextPTs(); pt != 99 || red != 0 || !ok {
		t.Errorf("plain %d %d %v", pt, red, ok)
	}
	if _, _, ok := (&Video{Codecs: []VideoCodec{{PT: 96, Name: "H264"}}}).TextPTs(); ok {
		t.Error("no T.140 must not be ok")
	}
}

// TestData checks the data channel stream of a browser (RFC 8841): the
// parse of the offer, and an answer that accepts it on the transport
// of the audio.
func TestData(t *testing.T) {
	in := "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0 1\r\n" +
		"m=audio 9 UDP/TLS/RTP/SAVPF 0\r\nc=IN IP4 192.0.2.1\r\na=rtpmap:0 PCMU/8000\r\na=mid:0\r\na=rtcp-mux\r\n" +
		"a=ice-ufrag:abcd\r\na=ice-pwd:0123456789012345678901\r\na=fingerprint:sha-256 AA:BB\r\na=setup:actpass\r\n" +
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 0.0.0.0\r\na=mid:1\r\na=sctp-port:5000\r\na=max-message-size:262144\r\n"
	s, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	d := s.Data
	if d == nil || d.Index != 1 || d.MID != "1" || d.SCTPPort != 5000 || d.MaxMessage != 262144 {
		t.Fatalf("data %+v", d)
	}
	ans := &Session{ID: 2, Addr: netip.MustParseAddrPort("198.51.100.1:5000"), Codecs: []Codec{PCMU}, Other: s.Other,
		MID: "0", Bundle: true, ICEUfrag: "wxyz", ICEPwd: "p", Fingerprint: "sha-256 CC:DD", Setup: "passive",
		Data: &Data{Index: 1, MID: "1", MaxMessage: 65536}}
	out := string(ans.Marshal())
	for _, want := range []string{"a=group:BUNDLE 0 1\r\n", "m=application 5000 UDP/DTLS/SCTP webrtc-datachannel\r\na=mid:1\r\na=sctp-port:5000\r\na=max-message-size:65536\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "m=application 0") {
		t.Errorf("the data stream is refused:\n%s", out)
	}
}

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

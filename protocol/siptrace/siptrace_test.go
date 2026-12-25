package siptrace

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/pcap"
)

// msg makes a SIP message.
func msg(first, callID, cseq string, body string) []byte {
	return []byte(first + "\r\nVia: SIP/2.0/UDP 192.0.2.1;branch=z9hG4bK1\r\nFrom: \"Ann\" <sip:201@pbx>;tag=a\r\nTo: <sip:15552234567@pbx>\r\nCall-ID: " + callID +
		"\r\nCSeq: " + cseq + "\r\nContent-Length: " + itoa(len(body)) + "\r\n\r\n" + body)
}

func itoa(n int) string { return strconv.Itoa(n) }

// TestRecorder checks a call over UDP and a TCP stream in pieces.
func TestRecorder(t *testing.T) {
	r := New(2, 0)
	var tapped int
	stop := r.Tap(func(Message) { tapped++ })
	r.SIPTraceRead("UDP", "0.0.0.0:5060", "192.0.2.10:5060", msg("INVITE sip:15552234567@pbx SIP/2.0", "c1", "1 INVITE", "v=0\r\n"))
	r.SIPTraceWrite("UDP", "0.0.0.0:5060", "192.0.2.10:5060", msg("SIP/2.0 100 Trying", "c1", "1 INVITE", ""))
	r.SIPTraceWrite("UDP", "0.0.0.0:5060", "198.51.100.5:5060", msg("INVITE sip:15552234567@itsp SIP/2.0", "c2", "1 INVITE", ""))
	r.SIPTraceWrite("UDP", "0.0.0.0:5060", "192.0.2.10:5060", msg("SIP/2.0 200 OK", "c1", "1 INVITE", ""))
	stop()
	// A TCP stream: two messages and a keep-alive, cut in odd places.
	stream := append(append([]byte("\r\n\r\n"), msg("OPTIONS sip:pbx SIP/2.0", "c3", "7 OPTIONS", "")...), msg("SIP/2.0 404 Not Found", "c3", "7 OPTIONS", "")...)
	for _, part := range [][]byte{stream[:10], stream[10:150], stream[150:]} {
		r.SIPTraceRead("TCP", "192.0.2.1:5060", "192.0.2.20:40000", part)
	}
	if tapped != 4 {
		t.Errorf("tapped %d, want 4", tapped)
	}
	// Two Call-IDs fit: c1 went.
	d := r.Dialogs(nil, 0)
	if len(d) != 2 || d[0].CallID != "c3" || d[1].CallID != "c2" {
		t.Fatalf("dialogs = %+v", d)
	}
	if d[0].Method != "OPTIONS" || d[0].Status != 404 || d[0].Messages != 2 || d[0].From != "201" {
		t.Errorf("c3 = %+v", d[0])
	}
	if len(r.streams) != 0 {
		t.Errorf("streams left: %d", len(r.streams))
	}
}

// TestLadder checks the columns and the arrows.
func TestLadder(t *testing.T) {
	r := New(0, 0)
	r.SIPTraceRead("UDP", "0.0.0.0:5060", "192.0.2.10:5060", msg("INVITE sip:15552234567@pbx SIP/2.0", "a", "1 INVITE", ""))
	r.SIPTraceWrite("UDP", "0.0.0.0:5060", "198.51.100.5:5060", msg("INVITE sip:15552234567@itsp SIP/2.0", "b", "1 INVITE", ""))
	r.SIPTraceRead("UDP", "0.0.0.0:5060", "198.51.100.5:5060", msg("SIP/2.0 180 Ringing", "b", "1 INVITE", ""))
	r.SIPTraceWrite("UDP", "0.0.0.0:5060", "192.0.2.10:5060", msg("SIP/2.0 180 Ringing", "a", "1 INVITE", ""))
	l := MakeLadder(r.Messages("a", "b"))
	if strings.Join(l.Columns, " ") != "192.0.2.10:5060 D-PBX 198.51.100.5:5060" {
		t.Fatalf("columns = %v", l.Columns)
	}
	want := []Arrow{{From: 0, To: 1, Label: "INVITE"}, {From: 1, To: 2, Label: "INVITE"}, {From: 2, To: 1, Label: "180 Ringing", Status: 180}, {From: 1, To: 0, Label: "180 Ringing", Status: 180}}
	for i, a := range l.Arrows {
		a.At = 0
		if a != want[i] {
			t.Errorf("arrow %d = %+v, want %+v", i, a, want[i])
		}
	}
	var buf bytes.Buffer
	w, _ := pcap.NewWriter(&buf)
	if err := WritePCAP(w, r.Messages("a")); err != nil || buf.Len() < 24+2*28 {
		t.Errorf("pcap: %v, %d bytes", err, buf.Len())
	}
}

// TestUser reads the user of From and To.
func TestUser(t *testing.T) {
	for in, want := range map[string]string{`"Ann" <sip:201@pbx>;tag=1`: "201", "<sips:+15550001111@x>": "+15550001111", "<sip:pbx>": "", "": ""} {
		if got := user(in); got != want {
			t.Errorf("user(%q) = %q, want %q", in, got, want)
		}
	}
}

// BenchmarkTrace measures one UDP message.
func BenchmarkTrace(b *testing.B) {
	r := New(0, 0)
	m := msg("INVITE sip:15552234567@pbx SIP/2.0", "c1", "1 INVITE", strings.Repeat("v=0\r\n", 40))
	r.now = func() time.Time { return time.Time{} }
	for b.Loop() {
		r.SIPTraceRead("UDP", "0.0.0.0:5060", "192.0.2.10:5060", m)
	}
}

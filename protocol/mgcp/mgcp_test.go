package mgcp

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestParse checks a command with a session description, and a
// response.
func TestParse(t *testing.T) {
	in := "CRCX 1204 aaln/1@rgw.example.net MGCP 1.0\r\n" +
		"C: A3C47F21456789F0\r\nL: p:20, a:PCMU\r\nm: sendrecv\r\n\r\n" +
		"v=0\r\nc=IN IP4 192.0.2.1\r\nm=audio 3456 RTP/AVP 0\r\n"
	m, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if m.Verb != CRCX || m.TxID != 1204 || m.Endpoint != "aaln/1@rgw.example.net" || m.Get("M") != "sendrecv" || m.Get(CallID) != "A3C47F21456789F0" {
		t.Errorf("command: %+v", m)
	}
	if !strings.HasPrefix(string(m.SDP), "v=0") {
		t.Errorf("sdp: %q", m.SDP)
	}
	if got := string(m.Append(nil)); got != strings.Replace(in, "m: sendrecv", "m: sendrecv", 1) {
		t.Errorf("append:\n%q\nwant\n%q", got, in)
	}

	r, err := Parse([]byte("200 1204 OK\nI: FDE234C8\n\nv=0\n"))
	if err != nil || !r.Response() || r.Code != 200 || r.TxID != 1204 || r.Get("i") != "FDE234C8" || r.SDP == nil {
		t.Errorf("response: %+v %v", r, err)
	}
	// A piggyback datagram gives the first message.
	r, err = Parse([]byte("200 7 OK\n.\nNTFY 8 aaln/1@gw MGCP 1.0\n"))
	if err != nil || r.TxID != 7 {
		t.Errorf("piggyback: %+v %v", r, err)
	}
	for _, bad := range []string{"", "CRCX", "CRCX 0 a@b MGCP 1.0", "CRCX 1 a@b SIP 2.0", "1000 1 OK", "200 x OK"} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// TestEvents checks the observed events and the endpoint names.
func TestEvents(t *testing.T) {
	ev := ParseEvents("L/hd, D/5,d/#, hu, L/oc(N)@A2")
	want := []Event{{"L", "hd"}, {"D", "5"}, {"D", "#"}, {"", "hu"}, {"L", "oc"}}
	if len(ev) != len(want) {
		t.Fatalf("%v", ev)
	}
	for i := range want {
		if ev[i] != want[i] {
			t.Errorf("%d: %v, want %v", i, ev[i], want[i])
		}
	}
	if l, d := Endpoint("aaln/1@gw1.example"); l != "aaln/1" || d != "gw1.example" {
		t.Errorf("endpoint %q %q", l, d)
	}
}

// TestConn checks the retransmission of a command and the response to
// a command that comes again.
func TestConn(t *testing.T) {
	ca, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gw, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	go ca.Serve(ctx, func(m *Message, _ netip.AddrPort) *Message {
		calls.Add(1)
		return &Message{Code: 200, Text: "OK"}
	})
	var got atomic.Int32
	go gw.Serve(ctx, func(m *Message, _ netip.AddrPort) *Message {
		got.Add(1)
		return (&Message{Code: 200}).Set(ConnectionID, "C1")
	})
	r, err := ca.Send(ctx, &Message{Verb: CRCX, Endpoint: "aaln/1@gw"}, gw.LocalAddr())
	if err != nil || r.Get(ConnectionID) != "C1" {
		t.Fatalf("send: %+v %v", r, err)
	}

	// A command that comes twice runs the handler once, and gets the
	// response twice.
	raw, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(ca.LocalAddr()))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	cmd := (&Message{Verb: NTFY, TxID: 55, Endpoint: "aaln/1@gw"}).Set(Observed, "L/hd").Append(nil)
	buf := make([]byte, 1500)
	for range 2 {
		raw.Write(cmd)
		raw.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := raw.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if r, err := Parse(buf[:n]); err != nil || r.Code != 200 || r.TxID != 55 {
			t.Fatalf("response: %+v %v", r, err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("handler ran %d times", n)
	}

	// No answer: Send stops at the end of its context.
	dead, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer dead.Close()
	sctx, scancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer scancel()
	if _, err := ca.Send(sctx, &Message{Verb: AUEP, Endpoint: "x@y"}, dead.LocalAddr().(*net.UDPAddr).AddrPort()); err == nil {
		t.Error("no error without an answer")
	}
	buf2 := make([]byte, 1500)
	dead.SetReadDeadline(time.Now().Add(time.Second))
	copies := 0
	for {
		if _, _, err := dead.ReadFrom(buf2); err != nil {
			break
		}
		copies++
	}
	if copies < 2 {
		t.Errorf("%d copies, want a retransmission", copies)
	}
}

// BenchmarkParse measures the parse of a Notify with one digit, the
// most common message of a call.
func BenchmarkParse(b *testing.B) {
	pkt := []byte("NTFY 2002 aaln/1@rgw.example.net MGCP 1.0\r\nN: ca@ca1.example.net:2727\r\nX: 0123456789AC\r\nO: D/5\r\n")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse(pkt); err != nil {
			b.Fatal(err)
		}
	}
}

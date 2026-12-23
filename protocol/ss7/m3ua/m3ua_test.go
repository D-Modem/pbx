package m3ua

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/ss7/sctp"
)

func TestMessageRoundTrip(t *testing.T) {
	d := ProtocolData{OPC: 1001, DPC: 2002, SI: SIISUP, NI: 2, SLS: 7, Data: []byte{1, 2, 3, 4, 5}}
	b := NewData(42, d).Append(nil)
	if len(b)%4 != 0 {
		t.Fatalf("length %d is not padded", len(b))
	}
	m, err := Decode(b)
	if err != nil || m.Type != TypeData {
		t.Fatal(m, err)
	}
	if rc, _ := m.Uint32(TagRoutingContext); rc != 42 {
		t.Errorf("rc %d", rc)
	}
	v, _ := m.Get(TagProtocolData)
	got, err := ParseProtocolData(v)
	if err != nil || got.OPC != 1001 || got.DPC != 2002 || got.SI != SIISUP || got.SLS != 7 || !bytes.Equal(got.Data, d.Data) {
		t.Errorf("protocol data %+v, %v", got, err)
	}
	for _, bad := range [][]byte{nil, {2, 0, 1, 1, 0, 0, 0, 8}, {1, 0, 1, 1, 0, 0, 0, 99}, {1, 0, 1, 1, 0, 0, 0, 12, 0, 1, 0, 9}} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("Decode(%x) accepted", bad)
		}
	}
}

// udpPair returns two UDP sockets on loopback, connected to each other.
func udpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ca, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	cb, err := net.DialUDP("udp", nil, ca.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	return sctp.PeerConn(ca, cb.LocalAddr().(*net.UDPAddr)), cb
}

// pair makes two associations over SCTP over UDP on loopback: an ASP
// and a server.
func pair(t *testing.T, asp, srv Config, ah, sh Handler) (*Association, *Association) {
	t.Helper()
	ca, cb := udpPair(t)
	var server sctp.Conn
	done := make(chan error, 1)
	go func() {
		var err error
		server, err = sctp.AcceptUDP(cb, PPID)
		done <- err
	}()
	client, err := sctp.DialUDP(ca, PPID)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	srv.Role, asp.Role = RoleServer, RoleASP
	s, err := Start(context.Background(), server, srv, sh)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := Start(ctx, client, asp, ah)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close(); s.Close() })
	return a, s
}

func TestAssociation(t *testing.T) {
	got := make(chan ProtocolData, 4)
	dest := make(chan bool, 4)
	a, s := pair(t, Config{RoutingContext: 7, TrafficMode: TrafficLoadshare, Heartbeat: 100 * time.Millisecond},
		Config{RoutingContext: 7},
		Handler{Data: func(rc uint32, d ProtocolData) {
			d.Data = append([]byte(nil), d.Data...)
			got <- d
		}, Destination: func(pc uint32, ok bool) {
			if pc == 3003 {
				dest <- ok
			}
		}},
		Handler{Data: func(rc uint32, d ProtocolData) {
			if rc != 7 {
				t.Errorf("rc %d", rc)
			}
		}})
	if a.State() != StateActive {
		t.Fatalf("ASP state %s", a.State())
	}
	// The server is active once it handled ASPAC.
	deadline := time.Now().Add(2 * time.Second)
	for s.State() != StateActive && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := s.Send(ProtocolData{OPC: 2, DPC: 1, SI: SIISUP, SLS: 3, Data: []byte("IAM")}); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-got:
		if string(d.Data) != "IAM" || d.OPC != 2 {
			t.Errorf("got %+v", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no DATA")
	}
	s.Announce(false, 3003)
	s.Announce(true, 3003)
	for _, want := range []bool{false, true} {
		select {
		case ok := <-dest:
			if ok != want {
				t.Errorf("destination %v, want %v", ok, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no DUNA or DAVA")
		}
	}
	// Heartbeats keep it up for some intervals.
	time.Sleep(500 * time.Millisecond)
	if a.State() != StateActive {
		t.Errorf("after heartbeats: %s", a.State())
	}
	a.Close()
	select {
	case <-a.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("close hangs")
	}
}

func TestWrongRoutingContext(t *testing.T) {
	ca, cb := udpPair(t)
	go func() {
		server, err := sctp.AcceptUDP(cb, PPID)
		if err == nil {
			s, _ := Start(context.Background(), server, Config{Role: RoleServer, RoutingContext: 1}, Handler{})
			t.Cleanup(func() { s.Close() })
		}
	}()
	client, err := sctp.DialUDP(ca, PPID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := Start(ctx, client, Config{RoutingContext: 2, Timeout: 200 * time.Millisecond}, Handler{}); err == nil {
		t.Fatal("ASPAC with a wrong routing context was accepted")
	}
}

func BenchmarkDataEncodeDecode(b *testing.B) {
	d := ProtocolData{OPC: 1, DPC: 2, SI: SIISUP, Data: make([]byte, 60)}
	buf := make([]byte, 0, 128)
	b.ReportAllocs()
	for b.Loop() {
		buf = NewData(7, d).Append(buf[:0])
		m, _ := Decode(buf)
		v, _ := m.Get(TagProtocolData)
		ParseProtocolData(v)
	}
}

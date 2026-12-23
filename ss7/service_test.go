package ss7

import (
	"net"
	"testing"
	"time"

	"github.com/D-Modem/pbx/ss7/m3ua"
)

// freeUDP returns a free UDP address on loopback.
func freeUDP(t *testing.T) string {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().String()
}

// TestTwoExchanges connects two D-PBX ends over SCTP over UDP and sends
// an ISUP message from one to the other through the MTP3 routers.
func TestTwoExchanges(t *testing.T) {
	ua, ub := freeUDP(t), freeUDP(t)
	b, err := Start(Config{PointCode: "2-2-2", Links: []LinkConfig{{Name: "to-a", Remote: ua, Local: ub, Transport: "udp",
		Role: "server", RoutingContext: 5}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a, err := Start(Config{PointCode: "1-1-1", Links: []LinkConfig{{Name: "to-b", Remote: ub, Local: ua, Transport: "udp",
		RoutingContext: 5, TrafficMode: "loadshare", Heartbeat: 1, Routes: []string{"2-2-2"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	got := make(chan m3ua.ProtocolData, 1)
	b.Router.Register(m3ua.SIISUP, func(link string, d m3ua.ProtocolData) {
		d.Data = append([]byte(nil), d.Data...)
		got <- d
	})
	dpc, _ := a.Format.ParsePC("2-2-2")
	deadline := time.Now().Add(10 * time.Second)
	for a.States()["to-b"] != m3ua.StateActive {
		if time.Now().After(deadline) {
			t.Fatalf("link state %v", a.States())
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		err := a.Router.Send(m3ua.ProtocolData{DPC: dpc, SI: m3ua.SIISUP, SLS: 1, Data: []byte{0x01}})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case d := <-got:
		if d.OPC != a.Router.Local() || d.DPC != dpc || d.Data[0] != 0x01 {
			t.Errorf("got %+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
	}
}

func TestConfigErrors(t *testing.T) {
	for _, c := range []Config{
		{PointCode: "9-9-9"},
		{PointCode: "1-1-1", Links: []LinkConfig{{Name: "x", Remote: "bad"}}},
		{PointCode: "1-1-1", Links: []LinkConfig{{Name: "x", Remote: "127.0.0.1:2905", Transport: "udp"}}},
		{PointCode: "1-1-1", Links: []LinkConfig{{Name: "x", Remote: "127.0.0.1:2905", Role: "sgp"}}},
		{PointCode: "1-1-1", Links: []LinkConfig{{Name: "x", Remote: "127.0.0.1:2905", Routes: []string{"1-2"}}}},
	} {
		if s, err := Start(c, nil); err == nil {
			s.Close()
			t.Errorf("%+v accepted", c)
		}
	}
}

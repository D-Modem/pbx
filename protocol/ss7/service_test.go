package ss7

import (
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
	"github.com/D-Modem/pbx/protocol/ss7/mtp2"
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
		{PointCode: "1-1-1", Links: []LinkConfig{{Name: "x", Remote: "127.0.0.1:2905", Protocol: "m2ua"}}},
		{PointCode: "1-1-1", Links: []LinkConfig{{Name: "x", Transport: "dahdi"}}},
		{PointCode: "1-1-1", Links: []LinkConfig{{Name: "x", Transport: "dahdi", Channel: 16, Protocol: "m3ua"}}},
		{PointCode: "1-1-1", Links: []LinkConfig{{Name: "x", Remote: "127.0.0.1:3565", Protocol: "m2pa", Role: "server"}}},
	} {
		if s, err := Start(c, nil); err == nil {
			s.Close()
			t.Errorf("%+v accepted", c)
		}
	}
}

// TestSTP sends ISUP messages between two exchanges A and C through an
// STP B: A to B on M2PA, B to C on M3UA.
func TestSTP(t *testing.T) {
	uab, uba, ubc, ucb := freeUDP(t), freeUDP(t), freeUDP(t), freeUDP(t)
	start := func(cfg Config) *Service {
		s, err := Start(cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	c := start(Config{PointCode: "3-3-3", Links: []LinkConfig{{Name: "to-b", Remote: ubc, Local: ucb, Transport: "udp", Role: "server"}}})
	start(Config{PointCode: "2-2-2", STP: true, Links: []LinkConfig{
		{Name: "to-a", Remote: uab, Local: uba, Transport: "udp", Protocol: "m2pa", Role: "server", Routes: []string{"1-1-1"}},
		{Name: "to-c", Remote: ucb, Local: ubc, Transport: "udp", Routes: []string{"3-3-3"}},
	}})
	a := start(Config{PointCode: "1-1-1", Links: []LinkConfig{{Name: "to-b", Remote: uba, Local: uab, Transport: "udp", Protocol: "m2pa"}}})

	atC, atA := make(chan m3ua.ProtocolData, 1), make(chan m3ua.ProtocolData, 1)
	c.Router.Register(m3ua.SIISUP, func(_ string, d m3ua.ProtocolData) {
		d.Data = append([]byte(nil), d.Data...)
		atC <- d
		// The answer goes back on the default route, through B.
		c.Router.Send(m3ua.ProtocolData{DPC: d.OPC, SI: m3ua.SIISUP, SLS: d.SLS, Data: []byte{0x10}})
	})
	a.Router.Register(m3ua.SIISUP, func(_ string, d m3ua.ProtocolData) {
		d.Data = append([]byte(nil), d.Data...)
		atA <- d
	})
	pcC, _ := a.Format.ParsePC("3-3-3")
	deadline := time.Now().Add(15 * time.Second)
	for {
		err := a.Router.Send(m3ua.ProtocolData{DPC: pcC, SI: m3ua.SIISUP, SLS: 3, Data: []byte{0x01}})
		if err == nil {
			select {
			case d := <-atC:
				if d.OPC != a.Router.Local() || d.Data[0] != 0x01 {
					t.Errorf("at C: %+v", d)
				}
			case <-time.After(time.Second):
				continue // B is not up to C yet
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case d := <-atA:
		if d.OPC != pcC || d.Data[0] != 0x10 {
			t.Errorf("at A: %+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer at A")
	}
}

// slot is one end of a simulated E1 timeslot.
type slot struct {
	in, out chan []byte
	done    chan struct{}
	once    sync.Once
}

func (s *slot) ReadFrame(buf []byte) (int, error) {
	select {
	case b := <-s.in:
		return copy(buf, b), nil
	case <-s.done:
		return 0, mtp2.ErrFailed
	}
}

func (s *slot) WriteFrame(b []byte) error {
	select {
	case s.out <- append([]byte(nil), b...):
	default:
	}
	return nil
}

func (s *slot) Close() error { s.once.Do(func() { close(s.done) }); return nil }

// TestTimeslot sends an ISUP message over MTP2 on a simulated
// timeslot: DAHDI channel 16 at one exchange and 47 at the other.
func TestTimeslot(t *testing.T) {
	ab, ba := make(chan []byte, 512), make(chan []byte, 512)
	oldOpen, oldProving := openSlot, slotProving
	openSlot = func(n int, _ *slog.Logger) (mtp2.Transport, error) {
		if n == 16 {
			return &slot{in: ba, out: ab, done: make(chan struct{})}, nil
		}
		return &slot{in: ab, out: ba, done: make(chan struct{})}, nil
	}
	slotProving = 50 * time.Millisecond
	defer func() { openSlot, slotProving = oldOpen, oldProving }()
	a, err := Start(Config{PointCode: "1-1-1", Links: []LinkConfig{{Name: "e1", Transport: "dahdi", Channel: 16}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Start(Config{PointCode: "2-2-2", Links: []LinkConfig{{Name: "e1", Transport: "dahdi", Channel: 47}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	got := make(chan m3ua.ProtocolData, 1)
	b.Router.Register(m3ua.SIISUP, func(_ string, d m3ua.ProtocolData) {
		d.Data = append([]byte(nil), d.Data...)
		got <- d
	})
	pcB, _ := a.Format.ParsePC("2-2-2")
	deadline := time.Now().Add(10 * time.Second)
	for a.Router.Send(m3ua.ProtocolData{DPC: pcB, SI: m3ua.SIISUP, Data: []byte{7}}) != nil {
		if time.Now().After(deadline) {
			t.Fatalf("states %v", a.States())
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case d := <-got:
		if d.OPC != a.Router.Local() || d.Data[0] != 7 {
			t.Errorf("%+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
	}
}

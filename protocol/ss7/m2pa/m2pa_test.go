package m2pa

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
	"github.com/D-Modem/pbx/protocol/ss7/mtp3"
	"github.com/D-Modem/pbx/protocol/ss7/sctp"
)

// pair makes two M2PA links over SCTP over UDP on loopback.
func pair(t *testing.T, fa, fb func(m3ua.ProtocolData)) (*Link, *Link) {
	t.Helper()
	ua, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ub, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ua.Close(); ub.Close() })
	ca := sctp.PeerConn(ua, ub.LocalAddr().(*net.UDPAddr))
	cb := sctp.PeerConn(ub, ua.LocalAddr().(*net.UDPAddr))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := Config{Format: mtp3.ITU, Proving: 100 * time.Millisecond}
	type res struct {
		l   *Link
		err error
	}
	got := make(chan res, 1)
	go func() {
		conn, err := sctp.AcceptUDP(cb, PPID)
		if err != nil {
			got <- res{nil, err}
			return
		}
		l, err := Start(ctx, conn, cfg, fb)
		got <- res{l, err}
	}()
	conn, err := sctp.DialUDP(ca, PPID)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Start(ctx, conn, cfg, fa)
	if err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.err != nil {
		t.Fatal(r.err)
	}
	return a, r.l
}

func TestLink(t *testing.T) {
	inB := make(chan m3ua.ProtocolData, 8)
	a, b := pair(t, func(m3ua.ProtocolData) {}, func(d m3ua.ProtocolData) {
		d.Data = bytes.Clone(d.Data)
		inB <- d
	})
	if a.State() != m3ua.StateActive || b.State() != m3ua.StateActive {
		t.Fatal("not in service")
	}
	for i := range 3 {
		d := m3ua.ProtocolData{OPC: 100, DPC: 200, SI: m3ua.SIISUP, NI: 2, SLS: uint8(i), Data: []byte{byte(i), 9}}
		if err := a.Send(d); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-inB:
			if got.OPC != 100 || got.DPC != 200 || got.SI != m3ua.SIISUP || got.NI != 2 || got.SLS != uint8(i) || !bytes.Equal(got.Data, d.Data) {
				t.Errorf("got %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no data")
		}
	}
	b.mu.Lock()
	if b.bsn != 2 {
		t.Errorf("BSN %d", b.bsn)
	}
	b.mu.Unlock()
	a.Close()
	select {
	case <-b.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the far end did not see the end")
	}
}

func TestMSU(t *testing.T) {
	for _, f := range []mtp3.Format{mtp3.ITU, mtp3.ANSI} {
		d := m3ua.ProtocolData{OPC: 0x3abc & f.Max(), DPC: 0x1234, SI: 5, NI: 2, MP: 1, SLS: 11, Data: []byte{1, 2}}
		got, err := f.ParseMSU(f.AppendMSU(nil, d))
		if err != nil || got.OPC != d.OPC || got.DPC != d.DPC || got.SLS != d.SLS || got.SI != 5 || got.NI != 2 || got.MP != 1 || !bytes.Equal(got.Data, d.Data) {
			t.Errorf("%v: %+v %v", f, got, err)
		}
	}
	// An ITU label from a capture: DPC 1, OPC 2, SLS 3.
	d, _ := mtp3.ITU.ParseMSU([]byte{0x85, 0x01, 0x80, 0x00, 0x30})
	if d.DPC != 1 || d.OPC != 2 || d.SLS != 3 || d.SI != 5 || d.NI != 2 {
		t.Errorf("%+v", d)
	}
}

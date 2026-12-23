package isup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/ss7"
	"github.com/D-Modem/pbx/protocol/ss7/isup"
	"github.com/D-Modem/pbx/service/guard"
)

// echoRouter answers and echoes until the call ends.
type echoRouter struct {
	dests   chan string
	callers chan guard.Caller
}

// Route answers the call and sends back its audio. The number 17
// is busy.
func (r *echoRouter) Route(ctx context.Context, call module.Call, dest string) error {
	r.dests <- dest
	r.callers <- call.Caller()
	if dest == "17" {
		return &module.DialError{Cause: 17, Text: "busy"}
	}
	call.Ring(ctx)
	call.Answer(ctx)
	m := call.Media()
	for {
		f, err := m.ReadFrame(ctx)
		if err != nil {
			return nil
		}
		m.WriteFrame(ctx, f)
	}
}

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

// freeBlock returns the first port of n free UDP ports on loopback,
// with a step of 2.
func freeBlock(t *testing.T, n int) int {
	t.Helper()
next:
	for base := 30000 + time.Now().Nanosecond()%20000&^1; ; base += 2 * n {
		for i := range n {
			c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: base + 2*i})
			if err != nil {
				continue next
			}
			c.Close()
		}
		return base
	}
}

// exchange starts an ss7 service and an ISUP channel.
func exchange(t *testing.T, pc, link string, l ss7.LinkConfig, g GroupConfig) (*Channel, *echoRouter) {
	t.Helper()
	l.Name, l.Transport = link, "udp"
	sig, err := ss7.Start(ss7.Config{PointCode: pc, Links: []ss7.LinkConfig{l}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sig.Close() })
	ch, err := New(Config{Groups: []GroupConfig{g}}, sig, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &echoRouter{dests: make(chan string, 4), callers: make(chan guard.Caller, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { ch.Receive(ctx, r); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return ch, r
}

func TestCallBetweenExchanges(t *testing.T) {
	old := isup.Reset
	isup.Reset = 50 * time.Millisecond
	defer func() { isup.Reset = old }()
	ua, ub := freeUDP(t), freeUDP(t)
	ma, mb := freeBlock(t, 4), freeBlock(t, 4)
	mcfg := func(l, r int) MediaConfig {
		return MediaConfig{Local: fmt.Sprintf("127.0.0.1:%d", l), Remote: fmt.Sprintf("127.0.0.1:%d", r)}
	}
	a, _ := exchange(t, "1-1-1", "to-b", ss7.LinkConfig{Remote: ub, Local: ua},
		GroupConfig{Name: "b", PointCode: "2-2-2", CICs: "1-4", Media: mcfg(ma, mb)})
	_, rb := exchange(t, "2-2-2", "to-a", ss7.LinkConfig{Remote: ua, Local: ub, Role: "server"},
		GroupConfig{Name: "a", PointCode: "1-1-1", CICs: "1-4", Media: mcfg(mb, ma), Context: "from-a"})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var leg module.Leg
	for {
		var err error
		leg, err = a.Dial(ctx, "isup:100@b", module.DialOptions{From: "+4420"})
		if err == nil {
			break
		}
		var de *module.DialError
		if !errors.As(err, &de) || de.Cause != 34 && de.Cause != 38 || ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if d := <-rb.dests; d != "100" {
		t.Errorf("dest %q", d)
	}
	if c := <-rb.callers; c.User != "+4420" || c.Trunk != "a" || c.Context != "from-a" {
		t.Errorf("caller %+v", c)
	}
	m := leg.Media()
	for i := range 5 {
		f := mediaFrame(m.Format(), byte(i))
		if err := m.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := m.ReadFrame(ctx)
		if err != nil || got.Payload[3] != byte(i) {
			t.Fatalf("frame %d: %v", i, err)
		}
		got.Release()
	}
	leg.Hangup(ctx, 16)

	_, err := a.Dial(ctx, "isup:17@b", module.DialOptions{})
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 17 {
		t.Errorf("busy: %v", err)
	}
	if _, err := a.Dial(ctx, "isup:12a@b", module.DialOptions{}); !errors.As(err, &de) || de.Cause != 28 {
		t.Errorf("bad number: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for _, s := range a.Circuits()["b"] {
		for s.State != "idle" && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			s = a.Circuits()["b"][s.CIC-1]
		}
		if s.State != "idle" {
			t.Errorf("circuit %+v", s)
		}
	}
}

// mediaFrame makes a G.711 frame filled with v.
func mediaFrame(f media.Format, v byte) *media.Frame {
	fr := media.NewFrame(f, 160)
	for i := range fr.Payload {
		fr.Payload[i] = v
	}
	return fr
}

func TestConfigErrors(t *testing.T) {
	sig, err := ss7.Start(ss7.Config{PointCode: "1-1-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sig.Close()
	ok := GroupConfig{Name: "x", PointCode: "2-2-2", CICs: "1-2", Media: MediaConfig{Local: "127.0.0.1:20000", Remote: "127.0.0.1:30000"}}
	for _, f := range []func(*GroupConfig){
		func(g *GroupConfig) { g.CICs = "5-1" },
		func(g *GroupConfig) { g.PointCode = "9-9-9" },
		func(g *GroupConfig) { g.Codec = "G722" },
		func(g *GroupConfig) { g.Media.Remote = "" },
		func(g *GroupConfig) { g.Media.Local = "127.0.0.1:65534" },
	} {
		g := ok
		f(&g)
		if _, err := New(Config{Groups: []GroupConfig{g}}, sig, nil); err == nil {
			t.Errorf("%+v accepted", g)
		}
	}
	if _, err := New(Config{Groups: []GroupConfig{ok}}, sig, nil); err != nil {
		t.Error(err)
	}
}

package multicast

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// listen opens a UDP socket on the loopback, in place of a group.
func listen(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// recv reads one packet.
func recv(t *testing.T, c *net.UDPConn) []byte {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	b := make([]byte, 1500)
	n, err := c.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	return b[:n]
}

// frame returns a mu-law frame of n bytes of one value.
func frame(v byte, n int) *media.Frame {
	f := media.NewFrame(media.G711u20, n)
	for i := range f.Payload {
		f.Payload[i] = v
	}
	return f
}

// TestRTP pages an RTP group in A-law.
func TestRTP(t *testing.T) {
	g := listen(t)
	c, err := newChannel(Config{Groups: map[string]Group{"lobby": {Addr: g.LocalAddr().String(), Codec: "pcma"}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	l, err := c.Dial(context.Background(), "multicast:lobby", module.DialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ep := l.Media()
	if ep.Format().Codec != media.CodecPCMA {
		t.Errorf("format %v", ep.Format())
	}
	ep.WriteFrame(context.Background(), &media.Frame{Event: true}) // dropped
	for range 2 {
		ep.WriteFrame(context.Background(), frame(0xFF, 160)) // mu-law silence
	}
	var p1, p2 rtp.Packet
	if err := p1.Parse(recv(t, g)); err != nil {
		t.Fatal(err)
	}
	if err := p2.Parse(recv(t, g)); err != nil {
		t.Fatal(err)
	}
	if p1.PayloadType != 8 || !p1.Marker || p2.Marker || p2.Seq != p1.Seq+1 || p2.Timestamp != p1.Timestamp+160 ||
		len(p1.Payload) != 160 || p1.Payload[0] != 0xD5 { // A-law silence
		t.Errorf("packets %+v %+v", p1, p2)
	}
	done := make(chan error, 1)
	go func() { _, err := ep.ReadFrame(context.Background()); done <- err }()
	l.Hangup(context.Background(), 16)
	if err := <-done; err != media.ErrClosed {
		t.Errorf("read after the hangup: %v", err)
	}
	if err := ep.WriteFrame(context.Background(), frame(0xFF, 160)); err != media.ErrClosed {
		t.Errorf("write after the hangup: %v", err)
	}
}

// TestPolycom pages a Polycom group: the alerts, two audio packets
// (the second with the redundant frame) and the end packets.
func TestPolycom(t *testing.T) {
	polycomGap, endDelay = time.Millisecond, time.Millisecond
	g := listen(t)
	c, err := newChannel(Config{Groups: map[string]Group{"all": {Addr: g.LocalAddr().String(), Format: "polycom", Channel: 50, CallerID: "Front desk"}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	l, err := c.Dial(context.Background(), "multicast:all", module.DialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range alertPackets {
		b := recv(t, g)
		if len(b) != 20 || b[0] != opAlert || b[1] != 50 || binary.BigEndian.Uint32(b[2:6]) != c.serial || b[6] != 13 ||
			string(b[7:17]) != "Front desk" || b[17] != 0 {
			t.Fatalf("alert %d: % x", i, b)
		}
	}
	ep := l.Media()
	ep.WriteFrame(context.Background(), frame(1, 160))
	ep.WriteFrame(context.Background(), frame(2, 160))
	a, b := recv(t, g), recv(t, g)
	if len(a) != 20+6+160 || a[0] != opTransmit || a[20] != codecG711u || a[26] != 1 {
		t.Errorf("first audio: %d bytes, % x", len(a), a[:27])
	}
	ts1, ts2 := binary.BigEndian.Uint32(a[22:26]), binary.BigEndian.Uint32(b[22:26])
	if len(b) != 20+6+320 || b[26] != 1 || b[26+160] != 2 || ts2 != ts1+160 {
		t.Errorf("second audio: %d bytes, timestamps %d %d", len(b), ts1, ts2)
	}
	l.Hangup(context.Background(), 16)
	for i := range endPackets {
		if b := recv(t, g); b[0] != opEnd {
			t.Fatalf("end %d: % x", i, b[:2])
		}
	}
}

// TestConfig checks the configuration.
func TestConfig(t *testing.T) {
	for _, g := range []Group{
		{Addr: "10.0.0.1:5000"},
		{Addr: "239.1.1.1"},
		{Addr: "239.1.1.1:5000", Codec: "g729"},
		{Addr: "239.1.1.1:5000", Format: "polycom", Channel: 5},
		{Addr: "239.1.1.1:5000", Format: "polycom", CallerID: "a caller id that is long"},
		{Addr: "239.1.1.1:5000", TTL: 300},
		{Addr: "239.1.1.1:5000", Format: "sip"},
	} {
		if _, err := New(Config{Groups: map[string]Group{"g": g}}); err == nil {
			t.Errorf("%+v: no error", g)
		}
	}
	c, err := New(Config{Groups: map[string]Group{"g": {Addr: "[ff02::1]:5000"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Dial(context.Background(), "multicast:other", module.DialOptions{}); err == nil {
		t.Error("unknown group")
	}
}

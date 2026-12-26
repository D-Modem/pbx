package unistim

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/unistim"
)

// routed is a call that the fake router got.
type routed struct {
	call module.Call
	dest string
}

// fakeRouter gives each call to a channel and holds it until the call
// ends.
type fakeRouter struct{ calls chan routed }

// Route records the call and waits for its end.
func (r *fakeRouter) Route(ctx context.Context, call module.Call, dest string) error {
	r.calls <- routed{call, dest}
	select {
	case <-call.(interface{ Ended() <-chan struct{} }).Ended():
	case <-ctx.Done():
	}
	return nil
}

// fakePhone is the UDP side of a phone in a test, with its RTP port.
type fakePhone struct {
	t    *testing.T
	conn *net.UDPConn
	rtp  *net.UDPConn
	seq  uint16
	buf  []byte
}

// newChannel starts a channel with one phone of two lines and one
// speed dial. It returns the channel, the fake phone (not connected)
// and the router.
func newChannel(t *testing.T) (*Channel, *fakePhone, *fakeRouter) {
	t.Helper()
	u, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	c, err := New(Config{Addr: "127.0.0.1:0", PhonePort: u.LocalAddr().(*net.UDPAddr).Port, Phones: []PhoneConfig{{
		MAC:        "00:1B:BA:01:02:03",
		Lines:      []LineConfig{{User: "201", Label: "Alice"}, {User: "202"}},
		SpeedDials: []SpeedDial{{Number: "600", Label: "Voicemail"}},
	}}, FirstDigit: 2, NextDigit: 1}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	addr, err := c.Listen()
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRouter{calls: make(chan routed, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Receive(ctx, r); close(done) }()
	t.Cleanup(func() { cancel(); c.Close(); <-done })
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(addr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return c, &fakePhone{t: t, conn: conn, rtp: u, buf: make([]byte, 1500)}, r
}

// raw sends a packet.
func (f *fakePhone) raw(b []byte) {
	f.t.Helper()
	if _, err := f.conn.Write(b); err != nil {
		f.t.Fatal(err)
	}
}

// send sends a request with the next sequence number.
func (f *fakePhone) send(d ...byte) {
	f.raw(append(unistim.Header{Seq: f.seq, Type: unistim.Request, Dir: unistim.FromPhone}.Append(nil), d...))
	f.seq++
}

// read returns the data of the next request of the server, and
// acknowledges it. It skips the acknowledgements.
func (f *fakePhone) read() []byte {
	f.t.Helper()
	for {
		f.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, err := f.conn.Read(f.buf)
		if err != nil {
			f.t.Fatalf("read: %v", err)
		}
		h, err := unistim.ParseHeader(f.buf[:n])
		if err != nil || h.Dir != unistim.ToPhone {
			f.t.Fatalf("bad packet % x", f.buf[:n])
		}
		if h.Type != unistim.Request {
			continue
		}
		f.raw(unistim.Header{Seq: h.Seq, Type: unistim.Ack, Dir: unistim.FromPhone}.Append(nil))
		return append([]byte(nil), f.buf[unistim.HeaderSize:n]...)
	}
}

// expect reads requests until one is equal to want, or has want as a
// prefix when prefix is true.
func (f *fakePhone) expect(want []byte, prefix bool) []byte {
	f.t.Helper()
	for {
		d := f.read()
		if bytes.Equal(d, want) || prefix && bytes.HasPrefix(d, want) {
			return d
		}
	}
}

// expectText reads requests until a display line has the text.
func (f *fakePhone) expectText(line int, s string) {
	f.t.Helper()
	f.expect(unistim.Text(line, s, false), false)
}

// event sends an event of the phone.
func (f *fakePhone) event(prefix []byte, d ...byte) {
	f.send(append(append([]byte(nil), prefix...), d...)...)
}

// key sends a key.
func (f *fakePhone) key(k byte) { f.event(prefixKey, k) }

// digits sends keypad keys.
func (f *fakePhone) digits(s string) {
	for _, d := range []byte(s) {
		k := byte(unistim.Key0) + d - '0'
		switch d {
		case '*':
			k = unistim.KeyStar
		case '#':
			k = unistim.KeyHash
		}
		f.key(k)
	}
}

// connect runs the start of a session: the discovery, the MAC address
// and the firmware version.
func (f *fakePhone) connect(mac []byte) {
	f.t.Helper()
	f.raw(discoveryPacket)
	for {
		// Skip the packets of the session before.
		f.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, err := f.conn.Read(f.buf)
		if err != nil {
			f.t.Fatalf("discovery: %v", err)
		}
		if bytes.Equal(f.buf[:n], unistim.DiscoveryAck) {
			break
		}
	}
	f.seq = 0
	f.event(prefixResume)
	f.expect(unistim.QueryMAC(), false)
	f.event(prefixMAC, append([]byte{0, 0}, mac...)...)
	f.expect([]byte{0x1a, 0x04, 0x01, 0x10}, false)
	f.event(prefixFirmware, []byte("0604DCJ\x00")...)
}

// The events of a phone, as in protocol/unistim.
var (
	discoveryPacket = []byte{0xff, 0xff, 0xff, 0xff, 0x02, 0x02, 0xff, 0xff, 0xff, 0xff, 0x9e, 0x03, 0x08}
	prefixResume    = []byte{0xff, 0xff, 0xff, 0xff, 0x9e, 0x03, 0x08}
	prefixMAC       = []byte{0xff, 0xff, 0xff, 0xff, 0x9a, 0x0d, 0x07}
	prefixFirmware  = []byte{0x00, 0x00, 0x00, 0x13, 0x9a, 0x0a, 0x02}
	prefixKey       = []byte{0x00, 0x00, 0x00, 0x13, 0x99, 0x04, 0x00}
	prefixOffHook   = []byte{0x00, 0x00, 0x00, 0x13, 0x99, 0x03, 0x04}
	prefixOnHook    = []byte{0x00, 0x00, 0x00, 0x13, 0x99, 0x03, 0x03}
	testMACBytes    = []byte{0x00, 0x1b, 0xba, 0x01, 0x02, 0x03}
)

// register connects the configured phone and waits for its main page.
func register(t *testing.T) (*Channel, *fakePhone, *fakeRouter) {
	c, f, r := newChannel(t)
	f.connect(testMACBytes)
	f.expect(unistim.Arrow(), false)
	return c, f, r
}

// TestConnect checks the start of the session of a phone that is not
// configured, and of a phone that is configured.
func TestConnect(t *testing.T) {
	c, f, _ := newChannel(t)
	f.connect([]byte{1, 2, 3, 4, 5, 6})
	f.expectText(1, "MAC 010203040506")

	// The phone restarts with the configured MAC address.
	f.connect(testMACBytes)
	f.expectText(0, "Alice (201)")
	f.expect(unistim.Fav(2, "Voicemail", unistim.IconPhone), false)
	f.expect(unistim.Arrow(), false)
	if p, _ := c.phoneOf("201"); p == nil {
		t.Fatal("the phone is not attached")
	}
	if u, ok := c.LocalUser("unistim:202"); !ok || u != "202" {
		t.Errorf("LocalUser %q %v", u, ok)
	}
}

// waitRoute returns the next call of the router.
func waitRoute(t *testing.T, r *fakeRouter) routed {
	t.Helper()
	select {
	case rc := <-r.calls:
		return rc
	case <-time.After(3 * time.Second):
		t.Fatal("no route")
	}
	return routed{}
}

// openAudio reads the request that opens the audio stream and returns
// the RTP address of D-PBX.
func (f *fakePhone) openAudio() netip.AddrPort {
	f.t.Helper()
	for {
		if a, ok := unistim.AudioDest(f.read()); ok {
			return a
		}
	}
}

// checkAudio sends RTP both ways between the fake phone and a call.
func checkAudio(t *testing.T, f *fakePhone, pbx netip.AddrPort, ep media.Endpoint) {
	t.Helper()
	pkt := rtp.Packet{PayloadType: 0, Seq: 1, Timestamp: 160, SSRC: 9, Payload: make([]byte, 160)}
	if _, err := f.rtp.WriteToUDPAddrPort(pkt.Append(nil), pbx); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	fr, err := ep.ReadFrame(ctx)
	if err != nil || len(fr.Payload) != 160 {
		t.Fatalf("read: %v", err)
	}
	fr.Release()
	out := media.NewFrame(ep.Format(), 160)
	out.Payload = out.Payload[:160]
	if err := ep.WriteFrame(ctx, out); err != nil {
		t.Fatal(err)
	}
	f.rtp.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1500)
	if n, _, err := f.rtp.ReadFromUDPAddrPort(buf); err != nil || n != 12+160 {
		t.Fatalf("phone got %d bytes: %v", n, err)
	}
}

// ended waits for the end of a call.
func ended(t *testing.T, c module.Call) {
	t.Helper()
	select {
	case <-c.(interface{ Ended() <-chan struct{} }).Ended():
	case <-time.After(3 * time.Second):
		t.Fatal("the call did not end")
	}
}

// TestOutgoing checks a call from the phone: the dial tone, the digits
// on the display, the route, the ringback, the answer, the audio and a
// key in the call.
func TestOutgoing(t *testing.T) {
	_, f, r := register(t)
	f.event(prefixOffHook)
	f.expect(unistim.Output(unistim.Handset, unistim.VolumeNormal, false), false)
	f.expect(unistim.Tone(350, 440), false)
	f.digits("20")
	f.expectText(1, "Number: 20")
	f.digits("2#")
	rc := waitRoute(t, r)
	if rc.dest != "202" || rc.call.Caller().User != "201" {
		t.Fatalf("route %q from %q", rc.dest, rc.call.Caller().User)
	}
	f.expectText(0, "Calling 202")
	rc.call.Ring(context.Background())
	f.expect(unistim.Tone(440, 480), false)
	rc.call.Answer(context.Background())
	f.expectText(0, "Connected")
	pbx := f.openAudio()
	checkAudio(t, f, pbx, rc.call.Media())

	f.digits("5")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ev, err := rc.call.Media().ReadFrame(ctx)
	if err != nil || !ev.Event {
		t.Fatalf("key: %v %v", ev, err)
	}

	f.event(prefixOnHook)
	ended(t, rc.call)
	f.expect(unistim.CloseAudio(), false)
	f.expectText(0, "Alice (201)")
}

// TestSpeedDial checks a speed dial key with the handset down, the
// busy tone, and the speaker key that ends the call.
func TestSpeedDial(t *testing.T) {
	_, f, r := register(t)
	f.key(unistim.KeyFav0 + 2)
	f.expect(unistim.Output(unistim.Speaker, unistim.VolumeNormal, false), false)
	rc := waitRoute(t, r)
	if rc.dest != "600" {
		t.Fatalf("dest %q", rc.dest)
	}
	rc.call.Hangup(context.Background(), 17)
	f.expectText(0, "Busy")
	f.expect(unistim.Tone(480, 620), false)
	f.key(unistim.KeySpeaker)
	f.expect(unistim.Lamp(unistim.LampSpeakerOff), false)
	f.expectText(0, "Alice (201)")
}

// TestIncoming checks a call to the phone: the ring, the caller on the
// display, the Answer soft key, the audio and the end from the far
// side.
func TestIncoming(t *testing.T) {
	c, f, _ := newChannel(t)
	if _, err := c.Dial(context.Background(), "unistim:201", module.DialOptions{}); !causeIs(err, 20) {
		t.Fatalf("not connected: %v", err)
	}
	if _, err := c.Dial(context.Background(), "unistim:999", module.DialOptions{}); !causeIs(err, 1) {
		t.Fatalf("unknown user: %v", err)
	}
	f.connect(testMACBytes)
	f.expect(unistim.Arrow(), false)
	type result struct {
		l   module.Leg
		err error
	}
	res := make(chan result, 1)
	go func() {
		l, err := c.Dial(context.Background(), "unistim:202", module.DialOptions{From: "5551234"})
		res <- result{l, err}
	}()
	f.expect(unistim.Ring(0, 3), false)
	f.expectText(0, "Call from 5551234")
	if !c.InCall("202") {
		t.Error("InCall")
	}
	if _, err := c.Dial(context.Background(), "unistim:201", module.DialOptions{}); !causeIs(err, 17) {
		t.Errorf("second call: %v", err)
	}
	f.key(unistim.KeySoft0)
	pbx := f.openAudio()
	var rs result
	select {
	case rs = <-res:
	case <-time.After(3 * time.Second):
		t.Fatal("no answer")
	}
	if rs.err != nil {
		t.Fatal(rs.err)
	}
	checkAudio(t, f, pbx, rs.l.Media())
	rs.l.Hangup(context.Background(), 16)
	f.expect(unistim.CloseAudio(), false)
	f.expectText(0, "Call ended")
	f.key(unistim.KeySoft0 + 3)
	f.expectText(0, "Alice (201)")
	if c.InCall("202") {
		t.Error("InCall after the end")
	}
}

// TestDecline checks the Reject soft key on a call that rings.
func TestDecline(t *testing.T) {
	c, f, _ := register(t)
	res := make(chan error, 1)
	go func() {
		_, err := c.Dial(context.Background(), "unistim:201", module.DialOptions{})
		res <- err
	}()
	f.expect(unistim.Ring(0, 3), false)
	f.key(unistim.KeySoft0 + 3)
	var de *module.DialError
	if err := <-res; !errors.As(err, &de) || de.Cause != 17 || !de.Declined {
		t.Fatalf("decline: %v", err)
	}
	f.expect(unistim.NoRing(), false)
}

// TestMWI checks the message bar.
func TestMWI(t *testing.T) {
	c, f, _ := register(t)
	c.SetMessageWaiting("201", 2, 0)
	f.expect(unistim.Lamp(unistim.LampBarOn), false)
	c.SetMessageWaiting("201", 0, 0)
	f.expect(unistim.Lamp(unistim.LampBarOff), false)
}

// TestRestart checks that a new discovery packet of a connected phone
// starts a new session.
func TestRestart(t *testing.T) {
	c, f, _ := register(t)
	old, _ := c.phoneOf("201")
	f.connect(testMACBytes)
	f.expect(unistim.Arrow(), false)
	if p, _ := c.phoneOf("201"); p == nil || p == old {
		t.Fatalf("phone %p, old %p", p, old)
	}
	select {
	case <-old.st.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the old station runs")
	}
}

// TestConfig checks the errors of the configuration.
func TestConfig(t *testing.T) {
	line := []LineConfig{{User: "1"}}
	for _, cfg := range []Config{
		{Phones: []PhoneConfig{{MAC: "0011223344", Lines: line}}},
		{Phones: []PhoneConfig{{MAC: "001122334455"}}},
		{Phones: []PhoneConfig{{MAC: "001122334455", Lines: line}, {MAC: "00-11-22-33-44-55", Lines: []LineConfig{{User: "2"}}}}},
		{Phones: []PhoneConfig{{MAC: "001122334455", Lines: line}, {MAC: "001122334466", Lines: line}}},
		{Phones: []PhoneConfig{{MAC: "001122334455", Lines: line, SpeedDials: make([]SpeedDial, 6)}}},
		{Phones: []PhoneConfig{{MAC: "001122334455", Lines: line, Ring: 9}}},
		{Codec: "G729"},
		{Allow: []string{"x"}},
		{RTPAddr: "::1"},
		{PhonePort: 70000},
	} {
		if _, err := New(cfg, nil); err == nil {
			t.Errorf("%+v: no error", cfg)
		}
	}
}

// causeIs tells if an error is a DialError with the cause.
func causeIs(err error, cause int) bool {
	var de *module.DialError
	return errors.As(err, &de) && de.Cause == cause
}

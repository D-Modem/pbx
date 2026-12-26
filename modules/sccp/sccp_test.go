package sccp

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sccp"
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

// fakePhone is the TCP side of a phone in a test.
type fakePhone struct {
	t    *testing.T
	conn net.Conn
	buf  []byte
}

// newChannel starts a channel with one phone of two lines and returns
// it with its address and its router.
func newChannel(t *testing.T) (*Channel, string, *fakeRouter) {
	t.Helper()
	c, err := New(Config{Addr: "127.0.0.1:0", Devices: []DeviceConfig{{
		Name:       "sep001122334455",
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
	return c, addr.String(), r
}

// connect opens a TCP session to the channel.
func connect(t *testing.T, addr string) *fakePhone {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &fakePhone{t: t, conn: conn, buf: make([]byte, sccp.HeaderSize+sccp.MaxData)}
}

// register connects and registers a phone with a device name, and
// waits for the acknowledgement.
func register(t *testing.T, addr, name string) *fakePhone {
	f := connect(t, addr)
	f.send(sccp.Register, regData(name))
	f.expect(sccp.RegisterAck)
	f.expect(sccp.CapabilitiesReq)
	return f
}

// regData makes the data of a Register message.
func regData(name string) []byte {
	b := make([]byte, 16)
	copy(b, name)
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = binary.LittleEndian.AppendUint32(b, 1)
	b = append(b, 127, 0, 0, 1)
	for _, v := range []uint32{7, 5, 0} {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	return append(b, 11, 0, 0, 0)
}

// u32s makes the data of a message of numbers.
func u32s(v ...uint32) []byte {
	var b []byte
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, x)
	}
	return b
}

// send writes a message to the channel.
func (f *fakePhone) send(id sccp.ID, data []byte) {
	f.t.Helper()
	if _, err := f.conn.Write(sccp.Message{ID: id, Data: data}.Append(nil)); err != nil {
		f.t.Fatal(err)
	}
}

// expect reads messages until one with the ID comes, and returns it.
func (f *fakePhone) expect(id sccp.ID) sccp.Message {
	f.t.Helper()
	f.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		m, err := sccp.Read(f.conn, f.buf)
		if err != nil {
			f.t.Fatalf("waiting for %#04x: %v", uint32(id), err)
		}
		if m.ID == id {
			return sccp.Message{ID: m.ID, Data: append([]byte(nil), m.Data...)}
		}
	}
}

// expectState reads messages until a CallState with the state comes.
func (f *fakePhone) expectState(state uint32) {
	f.t.Helper()
	for {
		m := f.expect(sccp.CallState)
		if binary.LittleEndian.Uint32(m.Data) == state {
			return
		}
	}
}

// key sends a keypad button.
func (f *fakePhone) key(d byte) {
	code := uint32(d - '0')
	switch d {
	case '*':
		code = 0x0e
	case '#':
		code = 0x0f
	}
	f.send(sccp.KeypadButton, u32s(code, 1, 0))
}

// TestRegister checks the registration and the answers about the
// buttons.
func TestRegister(t *testing.T) {
	_, addr, _ := newChannel(t)
	bad := connect(t, addr)
	bad.send(sccp.Register, regData("SEP999999999999"))
	bad.expect(sccp.RegisterReject)

	f := register(t, addr, "SEP001122334455")
	f.send(sccp.ButtonTemplateReq, nil)
	m := f.expect(sccp.ButtonTemplate)
	if n := binary.LittleEndian.Uint32(m.Data[4:]); n != 3 || m.Data[12] != 1 || m.Data[13] != sccp.StimLine || m.Data[17] != sccp.StimSpeedDial {
		t.Errorf("buttons: % x", m.Data[:20])
	}
	f.send(sccp.LineStatReq, u32s(1))
	m = f.expect(sccp.LineStat)
	if string(m.Data[4:7]) != "201" || string(m.Data[28:33]) != "Alice" {
		t.Errorf("line stat: %q", m.Data[:40])
	}
	f.send(sccp.SpeedDialStatReq, u32s(1))
	if m = f.expect(sccp.SpeedDialStat); string(m.Data[4:7]) != "600" {
		t.Errorf("speed dial: %q", m.Data[:12])
	}
	f.send(sccp.KeepAlive, nil)
	f.expect(sccp.KeepAliveAck)
}

// phoneRTP opens the RTP port of a fake phone.
func phoneRTP(t *testing.T) *net.UDPConn {
	t.Helper()
	u, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	return u
}

// openMedia answers OpenReceiveChannel with the RTP port of the fake
// phone, and returns the address of D-PBX from StartMediaTransmission.
func (f *fakePhone) openMedia(u *net.UDPConn) netip.AddrPort {
	f.t.Helper()
	m := f.expect(sccp.OpenReceiveChannel)
	ref := binary.LittleEndian.Uint32(m.Data)
	if codec := binary.LittleEndian.Uint32(m.Data[12:]); codec != sccp.CodecULaw {
		f.t.Errorf("codec %d", codec)
	}
	ack := u32s(0)
	ack = append(ack, 127, 0, 0, 1)
	f.send(sccp.OpenReceiveChannelAck, append(ack, u32s(uint32(u.LocalAddr().(*net.UDPAddr).Port), ref)...))
	m = f.expect(sccp.StartMediaTransmission)
	ip := netip.AddrFrom4([4]byte(m.Data[8:12]))
	return netip.AddrPortFrom(ip, uint16(binary.LittleEndian.Uint32(m.Data[12:])))
}

// checkAudio sends RTP both ways between the fake phone and a call.
func checkAudio(t *testing.T, u *net.UDPConn, pbx netip.AddrPort, ep media.Endpoint) {
	t.Helper()
	pkt := rtp.Packet{PayloadType: 0, Seq: 1, Timestamp: 160, SSRC: 9, Payload: make([]byte, 160)}
	if _, err := u.WriteToUDPAddrPort(pkt.Append(nil), pbx); err != nil {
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
	u.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1500)
	if n, _, err := u.ReadFromUDPAddrPort(buf); err != nil || n != 12+160 {
		t.Fatalf("phone got %d bytes: %v", n, err)
	}
}

// TestOutgoing checks a call from the phone: the dial tone, the digits,
// the route, the answer, the audio and a key in the call.
func TestOutgoing(t *testing.T) {
	_, addr, r := newChannel(t)
	f := register(t, addr, "SEP001122334455")
	f.send(sccp.OffHook, u32s(1, 0))
	if m := f.expect(sccp.StartTone); binary.LittleEndian.Uint32(m.Data) != sccp.ToneDial {
		t.Fatalf("tone %d", binary.LittleEndian.Uint32(m.Data))
	}
	for _, d := range []byte("202#") {
		f.key(d)
	}
	var rc routed
	select {
	case rc = <-r.calls:
	case <-time.After(3 * time.Second):
		t.Fatal("no route")
	}
	if rc.dest != "202" || rc.call.Caller().User != "201" {
		t.Fatalf("route %q from %q", rc.dest, rc.call.Caller().User)
	}
	rc.call.Ring(context.Background())
	f.expectState(sccp.StateRingOut)
	rc.call.Answer(context.Background())
	f.expectState(sccp.StateConnected)
	u := phoneRTP(t)
	pbx := f.openMedia(u)
	checkAudio(t, u, pbx, rc.call.Media())

	f.key('5')
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ev, err := rc.call.Media().ReadFrame(ctx)
	if err != nil || !ev.Event {
		t.Fatalf("key: %v %v", ev, err)
	}

	f.send(sccp.OnHook, u32s(1, 0))
	select {
	case <-rc.call.(interface{ Ended() <-chan struct{} }).Ended():
	case <-time.After(3 * time.Second):
		t.Fatal("the call did not end")
	}
	f.expect(sccp.CloseReceiveChannel)
	f.expectState(sccp.StateOnHook)
}

// TestDigitTimeout checks that a number starts after the digit time,
// and that no digit gives the reorder tone.
func TestDigitTimeout(t *testing.T) {
	_, addr, r := newChannel(t)
	f := register(t, addr, "SEP001122334455")
	f.send(sccp.OffHook, nil)
	f.key('7')
	select {
	case rc := <-r.calls:
		if rc.dest != "7" {
			t.Errorf("dest %q", rc.dest)
		}
		rc.call.Hangup(context.Background(), 17)
	case <-time.After(3 * time.Second):
		t.Fatal("no route")
	}
	for {
		m := f.expect(sccp.StartTone)
		if binary.LittleEndian.Uint32(m.Data) == sccp.ToneBusy {
			break
		}
	}
	f.send(sccp.OnHook, nil)
	f.expectState(sccp.StateOnHook)

	f.send(sccp.OffHook, nil)
	for {
		m := f.expect(sccp.StartTone)
		if binary.LittleEndian.Uint32(m.Data) == sccp.ToneReorder {
			break
		}
	}
}

// TestIncoming checks a call to the phone: the ring, the answer, the
// audio and the end from the far side.
func TestIncoming(t *testing.T) {
	c, addr, _ := newChannel(t)
	if _, err := c.Dial(context.Background(), "sccp:201", module.DialOptions{}); !causeIs(err, 20) {
		t.Fatalf("not registered: %v", err)
	}
	f := register(t, addr, "SEP001122334455")
	type result struct {
		l   module.Leg
		err error
	}
	res := make(chan result, 1)
	go func() {
		l, err := c.Dial(context.Background(), "sccp:202", module.DialOptions{From: "5551234"})
		res <- result{l, err}
	}()
	m := f.expect(sccp.CallState)
	if st, inst := binary.LittleEndian.Uint32(m.Data), binary.LittleEndian.Uint32(m.Data[4:]); st != sccp.StateRingIn || inst != 2 {
		t.Fatalf("state %d on line %d", st, inst)
	}
	if m = f.expect(sccp.CallInfo); string(m.Data[40:47]) != "5551234" {
		t.Errorf("caller %q", m.Data[40:64])
	}
	f.expect(sccp.SetRinger)
	if !c.InCall("202") {
		t.Error("InCall")
	}
	if _, err := c.Dial(context.Background(), "sccp:201", module.DialOptions{}); !causeIs(err, 17) {
		t.Errorf("second call: %v", err)
	}
	f.send(sccp.OffHook, u32s(2, 0))
	u := phoneRTP(t)
	pbx := f.openMedia(u)
	var rs result
	select {
	case rs = <-res:
	case <-time.After(3 * time.Second):
		t.Fatal("no answer")
	}
	if rs.err != nil {
		t.Fatal(rs.err)
	}
	checkAudio(t, u, pbx, rs.l.Media())
	rs.l.Hangup(context.Background(), 16)
	f.expect(sccp.StopMediaTransmission)
	f.send(sccp.OnHook, nil)
	f.expectState(sccp.StateOnHook)
	if c.InCall("202") {
		t.Error("InCall after the end")
	}
}

// TestDecline checks the End Call soft key on a call that rings, and
// the end of the ring when the caller stops.
func TestDecline(t *testing.T) {
	c, addr, _ := newChannel(t)
	f := register(t, addr, "SEP001122334455")
	res := make(chan error, 1)
	go func() {
		_, err := c.Dial(context.Background(), "sccp:201", module.DialOptions{})
		res <- err
	}()
	f.expect(sccp.SetRinger)
	f.send(sccp.SoftKeyEvent, u32s(sccp.KeyEndCall, 1, 0))
	var de *module.DialError
	if err := <-res; !errors.As(err, &de) || de.Cause != 17 || !de.Declined {
		t.Fatalf("decline: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := c.Dial(ctx, "sccp:201", module.DialOptions{}); !causeIs(err, 19) {
		t.Fatalf("no answer: %v", err)
	}
	f.expectState(sccp.StateOnHook)
}

// TestMWI checks the message lamp.
func TestMWI(t *testing.T) {
	c, addr, _ := newChannel(t)
	f := register(t, addr, "SEP001122334455")
	c.SetMessageWaiting("201", 2, 0)
	m := f.expect(sccp.SetLamp)
	if st, mode := binary.LittleEndian.Uint32(m.Data), binary.LittleEndian.Uint32(m.Data[8:]); st != sccp.StimVoicemail || mode != sccp.LampOn {
		t.Errorf("lamp %d %d", st, mode)
	}
	if u, ok := c.LocalUser("sccp:202"); !ok || u != "202" {
		t.Errorf("LocalUser %q %v", u, ok)
	}
}

// TestConfig checks the errors of the configuration.
func TestConfig(t *testing.T) {
	for _, cfg := range []Config{
		{Devices: []DeviceConfig{{Name: "SEP12", Lines: []LineConfig{{User: "1"}}}}},
		{Devices: []DeviceConfig{{Name: "SEP001122334455"}}},
		{Devices: []DeviceConfig{{Name: "SEP001122334455", Lines: []LineConfig{{User: "1"}}}, {Name: "SEP001122334466", Lines: []LineConfig{{User: "1"}}}}},
		{Codecs: []string{"G729"}},
		{Allow: []string{"x"}},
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

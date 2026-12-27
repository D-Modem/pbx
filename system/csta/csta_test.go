package csta

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// fakePBX is the dialplan and the phones of a test.
type fakePBX struct {
	mu        sync.Mutex
	watch     func(module.LineEvent)
	originate []string // "target dest user"
	ended     []string
	moved     []string
	phone     []string // "user action"
}

// deps returns the Deps of the fake.
func (f *fakePBX) deps() Deps {
	return Deps{
		Watch: func(fn func(module.LineEvent)) func() {
			f.mu.Lock()
			f.watch = fn
			f.mu.Unlock()
			return func() {}
		},
		Originate: func(target, dest string, c guard.Caller, _ time.Duration) (string, <-chan error, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if dest == "000" {
				return "", nil, errors.New("busy")
			}
			f.originate = append(f.originate, target+" "+dest+" "+c.User)
			return "leg-1", nil, nil
		},
		EndCall: func(id string) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.ended = append(f.ended, id)
			return id == "call-1"
		},
		Redirect: func(id, _, exten string) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.moved = append(f.moved, id+" "+exten)
			return id == "call-1"
		},
		Phone: func(_ context.Context, user, action string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.phone = append(f.phone, user+" "+action)
			return nil
		},
	}
}

// emit sends a line event as the phones do.
func (f *fakePBX) emit(e module.LineEvent) {
	f.mu.Lock()
	fn := f.watch
	f.mu.Unlock()
	fn(e)
}

// client is a CTI client in a test.
type client struct {
	t  *testing.T
	c  net.Conn
	br *bufio.Reader
}

// request sends a request and returns the answer.
func (c *client) request(invoke, xml string) string {
	c.t.Helper()
	if _, err := c.c.Write(frame(invoke, []byte(xml))); err != nil {
		c.t.Fatal(err)
	}
	id, body := c.read()
	if id != invoke {
		c.t.Fatalf("invoke ID %q, want %q: %s", id, invoke, body)
	}
	return body
}

// read reads one message.
func (c *client) read() (string, string) {
	c.t.Helper()
	c.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	id, body, err := readMessage(c.br)
	if err != nil {
		c.t.Fatal(err)
	}
	return id, string(body)
}

// start runs a server and connects a client.
func start(t *testing.T) (*fakePBX, *client) {
	f := &fakePBX{}
	s, err := New(Config{}, f.deps())
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); cancel(); <-done })
	return f, &client{t, conn, bufio.NewReader(conn)}
}

// want checks that a message has all the parts.
func want(t *testing.T, msg string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(msg, p) {
			t.Fatalf("no %s in %s", p, msg)
		}
	}
}

const ed3 = `xmlns="http://www.ecma-international.org/standards/ecma-323/csta/ed3"`

// TestMonitor monitors a phone and checks the events of an incoming
// call, of a shared line, and of a call that the user makes.
func TestMonitor(t *testing.T) {
	f, c := start(t)
	ans := c.request("0001", `<?xml version="1.0"?><MonitorStart `+ed3+`><monitorObject><deviceObject>N&lt;201&gt;</deviceObject></monitorObject></MonitorStart>`)
	want(t, ans, "<MonitorStartResponse "+ed3+">", "<monitorCrossRefID>1</monitorCrossRefID>")

	in := module.LineEvent{User: "201", ID: "leg-a", Parent: "call-1", Peer: "+15551234", Incoming: true, State: module.LineRinging}
	f.emit(module.LineEvent{User: "202", ID: "x", Parent: "x", State: module.LineRinging, Incoming: true}) // not monitored
	f.emit(in)
	id, ev := c.read()
	if id != eventInvoke {
		t.Fatal(id)
	}
	want(t, ev, "<DeliveredEvent "+ed3+">", "<connection><callID>call-1</callID><deviceID>201</deviceID></connection>",
		"<callingDevice><deviceIdentifier>+15551234</deviceIdentifier></callingDevice>", "<alertingDevice><deviceIdentifier>201</deviceIdentifier>")
	// A shared line: the call answers on another line ID, and the ring
	// token ends after it. The client sees no clear.
	ans2 := in
	ans2.ID, ans2.State = "leg-b", module.LineConnected
	f.emit(ans2)
	_, ev = c.read()
	want(t, ev, "<EstablishedEvent", "<answeringDevice><deviceIdentifier>201</deviceIdentifier>")
	end := in
	end.State = module.LineEnded
	f.emit(end) // leg-a ends; leg-b stays
	ans2.State = module.LineEnded
	f.emit(ans2)
	_, ev = c.read()
	want(t, ev, "<ConnectionClearedEvent", "<droppedConnection><callID>call-1</callID>", "<cause>normalClearing</cause>")

	f.emit(module.LineEvent{User: "201", ID: "out-1", Parent: "out-1", Peer: "600", State: module.LineConnected})
	_, ev = c.read()
	want(t, ev, "<OriginatedEvent", "<calledDevice><deviceIdentifier>600</deviceIdentifier>")

	want(t, c.request("0002", `<MonitorStop `+ed3+`><monitorCrossRefID>1</monitorCrossRefID></MonitorStop>`), "<MonitorStopResponse")
	want(t, c.request("0003", `<MonitorStop `+ed3+`><monitorCrossRefID>1</monitorCrossRefID></MonitorStop>`), "<operation>invalidCrossRefID</operation>")
	f.emit(in) // no monitor: no event
	want(t, c.request("0004", `<SystemStatus `+ed3+`><systemStatus>normal</systemStatus></SystemStatus>`), "<SystemStatusResponse")
}

// TestControl checks MakeCall, ClearConnection, the transfers and an
// unknown service.
func TestControl(t *testing.T) {
	f, c := start(t)
	ans := c.request("0010", `<MakeCall><callingDevice>201</callingDevice><calledDirectoryNumber>sip:15552234567@x</calledDirectoryNumber></MakeCall>`)
	want(t, ans, "<MakeCallResponse", "<callID>leg-1</callID><deviceID>201</deviceID>", nsDefault)
	want(t, c.request("0011", `<MakeCall><callingDevice>201</callingDevice><calledDirectoryNumber>000</calledDirectoryNumber></MakeCall>`), "<CSTAErrorCode", "invalidCallingDeviceState")
	want(t, c.request("0012", `<ClearConnection><connectionToBeCleared><callID>call-1</callID><deviceID>201</deviceID></connectionToBeCleared></ClearConnection>`), "<ClearConnectionResponse")
	want(t, c.request("0013", `<ClearConnection><connectionToBeCleared><callID>nope</callID></connectionToBeCleared></ClearConnection>`), "invalidConnectionID")
	want(t, c.request("0014", `<SingleStepTransferCall><activeCall><callID>call-1</callID><deviceID>201</deviceID></activeCall><transferredTo>202</transferredTo></SingleStepTransferCall>`),
		"<SingleStepTransferCallResponse", "<transferredCall><callID>call-1</callID><deviceID>202</deviceID>")
	want(t, c.request("0015", `<DeflectCall><callToBeDiverted><callID>call-1</callID></callToBeDiverted><newDestination><deviceID>700</deviceID></newDestination></DeflectCall>`), "<DeflectCallResponse")
	want(t, c.request("0016", `<GenerateDigits/>`), "<systemResourceAvailibility>serviceNotSupported")
	want(t, c.request("0017", `not xml`), "<operation>generic</operation>")
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Join(f.originate, ",") != "sip:201 15552234567 201" || strings.Join(f.moved, ",") != "call-1 202,call-1 700" || len(f.ended) != 2 {
		t.Fatalf("%v %v %v", f.originate, f.moved, f.ended)
	}
}

// TestPhone checks AnswerCall, HoldCall and RetrieveCall on a desk
// phone, by device and by call ID.
func TestPhone(t *testing.T) {
	f, c := start(t)
	want(t, c.request("0020", `<AnswerCall><callToBeAnswered><callID>x</callID><deviceID>201</deviceID></callToBeAnswered></AnswerCall>`), "<AnswerCallResponse")
	f.emit(module.LineEvent{User: "202", ID: "line-9", Parent: "call-9", State: module.LineConnected})
	want(t, c.request("0021", `<HoldCall><callToBeHeld><callID>call-9</callID></callToBeHeld></HoldCall>`), "<HoldCallResponse")
	want(t, c.request("0022", `<RetrieveCall><callToBeRetrieved><callID>call-9</callID></callToBeRetrieved></RetrieveCall>`), "<RetrieveCallResponse")
	want(t, c.request("0023", `<HoldCall><callToBeHeld><callID>nope</callID></callToBeHeld></HoldCall>`), "invalidConnectionID")
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Join(f.phone, ",") != "201 answer,202 hold,202 resume" {
		t.Fatal(f.phone)
	}
}

// TestRefuse checks the allow list and a bad prefix.
func TestRefuse(t *testing.T) {
	s, err := New(Config{Allow: []string{"10.0.0.0/8"}}, (&fakePBX{}).deps())
	if err != nil {
		t.Fatal(err)
	}
	if s.allowed(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}) || !s.allowed(&net.TCPAddr{IP: net.IPv4(10, 1, 2, 3), Port: 1}) {
		t.Fatal("the allow list is wrong")
	}
	if _, err := New(Config{Allow: []string{"x"}}, (&fakePBX{}).deps()); err == nil {
		t.Fatal("a bad prefix is accepted")
	}
	if _, _, err := readMessage(strings.NewReader("\x01\x00\x00\x100000")); !errors.Is(err, ErrFrame) {
		t.Fatal(err)
	}
}

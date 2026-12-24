package espa

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/espa"
)

// texter keeps the texts and the events of the channel.
type texter struct {
	mu     sync.Mutex
	texts  map[string]string // target to body
	events []call
	got    chan struct{}
}

// SendText keeps the text; it refuses "sip:404".
func (t *texter) SendText(_ context.Context, target string, m module.Text) error {
	if target == "sip:404" {
		return errors.New("no such user")
	}
	t.mu.Lock()
	t.texts[target] = m.Body
	t.mu.Unlock()
	return nil
}

// Event keeps the event "espa.call".
func (t *texter) Event(kind string, data any) {
	t.mu.Lock()
	t.events = append(t.events, data.(call))
	t.mu.Unlock()
	t.got <- struct{}{}
}

// nurse is the nurse call system in a test: the control station.
type nurse struct {
	t *testing.T
	c net.Conn
}

// send writes characters.
func (n nurse) send(s string) {
	n.t.Helper()
	if _, err := n.c.Write([]byte(s)); err != nil {
		n.t.Fatal(err)
	}
}

// expect reads characters and compares them.
func (n nurse) expect(want string) {
	n.t.Helper()
	n.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(n.c, buf); err != nil || string(buf) != want {
		n.t.Fatalf("got %q, want %q (%v)", buf, want, err)
	}
}

// poll polls D-PBX until it has a block to send: D-PBX answers EOT
// until a status or a text waits.
func (n nurse) poll() {
	n.t.Helper()
	for range 100 {
		n.send("2\x05")
		n.c.SetReadDeadline(time.Now().Add(3 * time.Second))
		b := make([]byte, 1)
		if _, err := io.ReadFull(n.c, b); err != nil {
			n.t.Fatal(err)
		}
		if b[0] == '1' {
			n.expect("\x05")
			return
		}
		time.Sleep(10 * time.Millisecond) // EOT: nothing yet
	}
	n.t.Fatal("D-PBX had nothing to send")
}

// call sends one block to D-PBX: poll itself, select D-PBX, block, EOT.
func (n nurse) call(b espa.Block) {
	n.t.Helper()
	n.send("\x041\x052\x05")
	n.expect("\x06")
	n.send(string(b.Encode()))
	n.expect("\x06")
	n.send("\x04")
}

// TestChannel connects D-PBX to a nurse call system through a serial
// server and checks the texts, the events, the statuses and a text to
// a pager.
func TestChannel(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	tx := &texter{texts: map[string]string{}, got: make(chan struct{}, 8)}
	ch, err := New(Config{Links: map[string]Link{"ward": {
		Dial:   l.Addr().String(),
		Pagers: map[string][]string{"550": {"sip:201", "sip:202"}, "9": {"sip:404"}},
		Status: true,
	}}}, tx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ch.Receive(ctx, nil) }()
	defer func() { cancel(); <-done }()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	n := nurse{t, conn}

	n.call(espa.Block{Header: espa.HeaderCall, Records: []espa.Record{
		{ID: espa.RecAddress, Data: "550"}, {ID: espa.RecMessage, Data: "Room 12 bed 2"}, {ID: espa.RecPrio, Data: espa.PrioAlarm}}})
	<-tx.got
	tx.mu.Lock()
	if tx.texts["sip:201"] != "ALARM: Room 12 bed 2" || tx.texts["sip:202"] == "" || tx.events[0].Delivered != 2 || tx.events[0].Priority != "alarm" {
		t.Fatalf("%v %+v", tx.texts, tx.events)
	}
	tx.mu.Unlock()
	// The status waits for the poll of the nurse call system.
	n.poll()
	n.send("\x06")
	n.expect(string(espa.Block{Header: espa.HeaderStatus, Records: []espa.Record{
		{ID: espa.RecAddress, Data: "550"}, {ID: espa.RecMessage, Data: "Room 12 bed 2"}, {ID: espa.RecStatus, Data: espa.StatusPaged}}}.Encode()))
	n.send("\x06")
	n.expect("\x04")

	// No target takes the call: the status is "absent". The address
	// with no pager goes to sip:<address>.
	n.call(espa.Block{Header: espa.HeaderCall, Records: []espa.Record{{ID: espa.RecAddress, Data: "9"}}})
	<-tx.got
	n.poll()
	n.send("\x06")
	n.expect(string(espa.Block{Header: espa.HeaderStatus, Records: []espa.Record{
		{ID: espa.RecAddress, Data: "9"}, {ID: espa.RecStatus, Data: espa.StatusAbsent}}}.Encode()))
	n.send("\x06")
	n.expect("\x04")
	n.call(espa.Block{Header: espa.HeaderCall, Records: []espa.Record{{ID: espa.RecAddress, Data: "301"}, {ID: espa.RecType, Data: espa.TypeReset}}})
	<-tx.got
	n.call(espa.Block{Header: espa.HeaderCall, Records: []espa.Record{{ID: espa.RecAddress, Data: "302"}}})
	<-tx.got
	tx.mu.Lock()
	if tx.events[1].Delivered != 0 || !tx.events[2].Reset || tx.texts["sip:301"] != "" || tx.texts["sip:302"] != "Call 302" {
		t.Fatalf("%v %+v", tx.texts, tx.events)
	}
	tx.mu.Unlock()
	n.poll()
	n.send("\x06")
	n.expect(string(espa.Block{Header: espa.HeaderStatus, Records: []espa.Record{
		{ID: espa.RecAddress, Data: "302"}, {ID: espa.RecStatus, Data: espa.StatusPaged}}}.Encode()))
	n.send("\x06")
	n.expect("\x04")

	// A text to a pager of the paging system.
	res := make(chan error, 1)
	go func() {
		res <- ch.SendText(context.Background(), "espa:123", module.Text{From: "201", Body: "Call 201 ü"})
	}()
	n.poll()
	n.send("\x06")
	n.expect(string(espa.Block{Header: espa.HeaderCall, Records: []espa.Record{
		{ID: espa.RecAddress, Data: "123"}, {ID: espa.RecMessage, Data: "Call 201 ?"}}}.Encode()))
	n.send("\x06")
	n.expect("\x04")
	if err := <-res; err != nil {
		t.Fatal(err)
	}
	if err := ch.SendText(context.Background(), "espa:1@nolink", module.Text{}); !errors.Is(err, module.ErrNoText) {
		t.Fatal(err)
	}
}

// TestConfig checks the errors of the configuration.
func TestConfig(t *testing.T) {
	for _, l := range []Link{
		{},
		{Port: "/dev/ttyS0", Dial: "h:1"},
		{Port: "/dev/ttyS0", Format: "9N1"},
		{Dial: "h:1", Address: "12"},
		{Dial: "h:1", Address: "1"},
	} {
		if _, err := New(Config{Links: map[string]Link{"a": l}}, nil, nil); err == nil {
			t.Errorf("%+v gave no error", l)
		}
	}
	if _, err := New(Config{}, nil, nil); err == nil {
		t.Error("no links gave no error")
	}
}

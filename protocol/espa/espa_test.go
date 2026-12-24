package espa

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// TestEncode checks a block against example 1 of the specification:
// a call to receiver 123, 3 times, at normal priority.
func TestEncode(t *testing.T) {
	b := Block{Header: HeaderCall, Records: []Record{{RecAddress, "123"}, {RecCount, "3"}, {RecPrio, "3"}}}
	p := b.Encode()
	want := "\x011\x021\x1f123\x1e5\x1f3\x1e6\x1f3\x03"
	if string(p[:len(p)-1]) != want {
		t.Fatalf("%q", p)
	}
	var x byte
	for _, c := range p[1:] {
		x ^= c
	}
	if x != 0 {
		t.Fatalf("the parity of the block and the BCC is %#x, not 0", x)
	}
	got, err := Parse(p[1 : len(p)-2])
	if err != nil || got.Get(RecAddress) != "123" || got.Get(RecPrio) != "3" || got.Get(RecMessage) != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := Parse([]byte("1")); !errors.Is(err, ErrBlock) {
		t.Fatal("a block with no STX parsed")
	}
	if _, err := Parse([]byte("1\x02123")); !errors.Is(err, ErrBlock) {
		t.Fatal("a record with no US parsed")
	}
	if s := Text("Bett 3\nZimmer 12 ü", 16); s != "Bett 3 Zimmer 12" {
		t.Fatalf("%q", s)
	}
	if s := Text("Zi ü", 10); s != "Zi ?" {
		t.Fatalf("%q", s)
	}
}

// peer is the other end of a link in a test.
type peer struct {
	t *testing.T
	c net.Conn
}

// send writes characters to the station.
func (p peer) send(s string) {
	p.t.Helper()
	p.c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := p.c.Write([]byte(s)); err != nil {
		p.t.Fatal(err)
	}
}

// expect reads characters from the station and compares them.
func (p peer) expect(want string) {
	p.t.Helper()
	p.c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(p.c, buf); err != nil || string(buf) != want {
		p.t.Fatalf("got %q, want %q (%v)", buf, want, err)
	}
}

// start runs a station on one end of a pipe and returns the other end.
func start(t *testing.T, cfg Config) (*Link, peer) {
	a, b := net.Pipe()
	l := New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx, a); close(done) }()
	t.Cleanup(func() { cancel(); b.Close(); <-done })
	return l, peer{t, b}
}

// TestSlave checks the station as the paging system: the telephone
// system polls itself, selects the station and sends blocks. A bad
// BCC gets NAK with error 1, and Handle can refuse a block.
func TestSlave(t *testing.T) {
	got := make(chan Block, 4)
	_, p := start(t, Config{Handle: func(b Block) byte {
		if b.Header != HeaderCall {
			return ErrInvalid
		}
		got <- b
		return 0
	}})
	call := Block{Header: HeaderCall, Records: []Record{{RecAddress, "550"}, {RecMessage, "CALL ME 101"}}}
	p.send("\x041\x05" + "2\x05")
	p.expect("\x06")
	p.send(string(call.Encode()))
	p.expect("\x06")
	if b := <-got; b.Get(RecMessage) != "CALL ME 101" {
		t.Fatalf("%+v", b)
	}
	bad := call.Encode()
	bad[len(bad)-1] ^= 1
	p.send(string(bad))
	p.expect("1\x15")
	p.send(string(Block{Header: HeaderStatus}.Encode()))
	p.expect("3\x15")
	p.send("\x04")
	// A poll with nothing to send gets EOT.
	p.send("2\x05")
	p.expect("\x04")
}

// TestSlaveSend checks that a block waits for the poll of the peer.
func TestSlaveSend(t *testing.T) {
	l, p := start(t, Config{})
	status := Block{Header: HeaderStatus, Records: []Record{{RecAddress, "550"}, {RecStatus, StatusPaged}}}
	res := make(chan error, 1)
	go func() { res <- l.Send(context.Background(), status) }()
	// The station answers EOT until the block waits.
	for {
		p.send("\x042\x05")
		b := make([]byte, 1)
		p.c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.ReadFull(p.c, b); err != nil {
			t.Fatal(err)
		}
		if b[0] == '1' {
			break
		}
		time.Sleep(time.Millisecond)
	}
	p.expect("\x05")
	p.send("\x06")
	p.expect(string(status.Encode()))
	p.send("1\x15") // a transmission error: the station sends it again
	p.expect(string(status.Encode()))
	p.send("\x06")
	p.expect("\x04")
	if err := <-res; err != nil {
		t.Fatal(err)
	}
}

// TestControl checks the station as the control station: it polls the
// peer, takes a select, and polls itself to send.
func TestControl(t *testing.T) {
	got := make(chan Block, 1)
	l, p := start(t, Config{Address: '1', Peer: '2', Control: true, Poll: 20 * time.Millisecond,
		Handle: func(b Block) byte { got <- b; return 0 }})
	p.expect("2\x05")
	p.send("\x04") // nothing to send
	p.expect("2\x05")
	p.send("1\x05")
	p.expect("\x06")
	st := Block{Header: HeaderStatus, Records: []Record{{RecAddress, "7"}, {RecStatus, StatusAck}}}
	p.send(string(st.Encode()))
	p.expect("\x06")
	p.send("\x04")
	if b := <-got; b.Get(RecStatus) != StatusAck {
		t.Fatalf("%+v", b)
	}
	call := Block{Header: HeaderCall, Records: []Record{{RecAddress, "7"}}}
	res := make(chan error, 1)
	go func() { res <- l.Send(context.Background(), call) }()
	// The station can poll the peer first; then it polls itself.
	p.c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var buf bytes.Buffer
	b := make([]byte, 1)
	for !bytes.HasSuffix(buf.Bytes(), []byte("1\x052\x05")) {
		if _, err := p.c.Read(b); err != nil {
			t.Fatalf("%q %v", buf.Bytes(), err)
		}
		buf.WriteByte(b[0])
		if bytes.HasSuffix(buf.Bytes(), []byte("2\x05")) && !bytes.HasSuffix(buf.Bytes(), []byte("1\x052\x05")) {
			p.send("\x04") // a poll of the peer
		}
	}
	p.send("\x06")
	p.expect(string(call.Encode()))
	p.send("2\x15") // busy: the block is refused
	p.expect("\x04")
	if err := <-res; !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
}

// TestQueue checks that a full queue refuses a block and that Send
// stops when its context ends.
func TestQueue(t *testing.T) {
	l := New(Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := l.Send(ctx, Block{Header: "1"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	for range queueLen - 1 {
		l.jobs <- &job{ctx: ctx}
	}
	if err := l.Send(context.Background(), Block{Header: "1"}); !errors.Is(err, ErrQueue) {
		t.Fatal(err)
	}
}

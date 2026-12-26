package telex

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/baudot"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/protocol/itelex"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/mailer"
)

// channel is a fake "sip" channel: it records the text messages, and
// its Dial gives a leg with a teleprinter.
type channel struct {
	got  chan module.Text
	legs chan *leg
}

func (*channel) ModuleInfo() module.Info { return module.Info{ID: "channel.fake"} }
func (*channel) Scheme() string          { return "sip" }

// Dial gives a leg and sends it to the test.
func (c *channel) Dial(context.Context, string, module.DialOptions) (module.Leg, error) {
	l := &leg{d: moduletest.Duplex{In: media.NewPipe(media.G711u20, 200), Out: media.NewPipe(media.G711u20, 3000)},
		hung: make(chan struct{})}
	c.legs <- l
	return l, nil
}

// SendText records a message.
func (c *channel) SendText(_ context.Context, target string, t module.Text) error {
	t.To = target
	c.got <- t
	return nil
}

// leg is a leg to a teleprinter line.
type leg struct {
	d    moduletest.Duplex
	hung chan struct{}
	once sync.Once
}

func (l *leg) ID() string            { return "leg" }
func (l *leg) Media() media.Endpoint { return l.d }
func (l *leg) Hangup(context.Context, int) error {
	l.once.Do(func() { close(l.hung) })
	return nil
}

// setup loads app.telex with the fake channel.
//
//   - cfg: the configuration.
func setup(t *testing.T, cfg Config) (*App, *channel) {
	t.Helper()
	ch := &channel{got: make(chan module.Text, 8), legs: make(chan *leg, 2)}
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	sw.AddChannel(ch)
	raw, _ := json.Marshal(cfg)
	m, err := module.Load("app.telex", sw.Host("app.telex", func(v any) error { return json.Unmarshal(raw, v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	t.Cleanup(func() { a.Close() })
	return a, ch
}

// printer is a teleprinter on an ED1000 line: it sends the mark level
// while it is on.
type printer struct {
	d moduletest.Duplex // In goes to D-PBX, Out comes from D-PBX

	mu  sync.Mutex
	enc *baudot.Encoder
	on  bool
	got []byte
}

// newPrinter starts a teleprinter. It stops when the test ends.
//
//   - d: the audio of the line, as D-PBX sees it.
func newPrinter(t *testing.T, d moduletest.Duplex) *printer {
	p := &printer{d: d, enc: baudot.NewEncoderFor(baudot.Teleprinter), on: true}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			p.mu.Lock()
			s := make([]int16, 160)
			if p.on {
				s = p.enc.Read(160)
			}
			p.mu.Unlock()
			f := media.NewFrame(media.G711u20, 160)
			for i, v := range s {
				f.Payload[i] = g711.EncodeULaw(v)
			}
			if d.In.WriteFrame(ctx, f) != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	go func() {
		dec := baudot.NewDecoderFor(baudot.Teleprinter)
		pcm := make([]int16, 160)
		var out []byte
		for {
			f, err := d.Out.ReadFrame(ctx)
			if err != nil {
				return
			}
			for i, b := range f.Payload {
				pcm[i] = g711.DecodeULaw(b)
			}
			out = dec.Write(pcm[:len(f.Payload)], out[:0])
			f.Release()
			p.mu.Lock()
			p.got = append(p.got, out...)
			p.mu.Unlock()
		}
	}()
	return p
}

// typeText sends text from the teleprinter.
func (p *printer) typeText(text string) {
	p.mu.Lock()
	p.enc.Queue(text)
	p.mu.Unlock()
}

// drain waits until the teleprinter sent its text.
func (p *printer) drain() {
	for {
		p.mu.Lock()
		n := p.enc.Pending()
		p.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// off stops the signal of the teleprinter.
func (p *printer) off() {
	p.mu.Lock()
	p.on = false
	p.mu.Unlock()
}

// hear waits until the teleprinter printed want, for 15 s.
func (p *printer) hear(t *testing.T, want string) {
	t.Helper()
	limit := time.Now().Add(15 * time.Second)
	for time.Now().Before(limit) {
		p.mu.Lock()
		got := string(p.got)
		p.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the teleprinter printed %q, want %q", p.got, want)
}

// next returns the next text message, or fails after 10 s.
func next(t *testing.T, ch *channel) module.Text {
	t.Helper()
	select {
	case m := <-ch.got:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("no text message")
		return module.Text{}
	}
}

// runLine runs app.telex on a teleprinter call. It returns the
// teleprinter and the result of Run.
func runLine(t *testing.T, a *App) (*printer, chan error) {
	call := moduletest.NewMediaCall()
	call.From = &guard.Caller{User: "250"}
	p := newPrinter(t, call.M)
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), call, nil) }()
	return p, done
}

// wait waits for the end of Run.
func wait(t *testing.T, done chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("app.telex did not end")
	}
}

// TestLineToMessage sends a text message from a teleprinter.
func TestLineToMessage(t *testing.T) {
	t.Parallel()
	a, ch := setup(t, Config{Number: "234200", NoDirectory: true})
	p, done := runLine(t, a)
	p.hear(t, "NR? ")
	p.typeText("M 201\r\nHELLO\r\nNNNN")
	if m := next(t, ch); m.To != "sip:201" || m.Body != "HELLO" || m.From != "250" || m.Name != "Telex 250" {
		t.Errorf("message %+v", m)
	}
	p.hear(t, "OK")
	p.off()
	wait(t, done)
}

// TestLineToMail sends an email from a teleprinter, by a name.
func TestLineToMail(t *testing.T) {
	t.Parallel()
	a, _ := setup(t, Config{NoDirectory: true, Mail: map[string]string{"ann": "ann@example.com"}})
	mails := make(chan mailer.Message, 1)
	a.sendMail = func(_ context.Context, m mailer.Message) error { mails <- m; return nil }
	p, done := runLine(t, a)
	p.hear(t, "NR? ")
	p.typeText("E ANN+")
	p.typeText("CALL ME\r\n")
	p.drain()
	p.off()
	select {
	case m := <-mails:
		if m.To != "ann@example.com" || m.Text != "CALL ME\n" || m.Subject != "Telex 250" {
			t.Errorf("email %+v", m)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no email")
	}
	wait(t, done)
}

// TestLineUnknown types a number that the number server does not know.
func TestLineUnknown(t *testing.T) {
	t.Parallel()
	a, _ := setup(t, Config{})
	a.query = func(string, uint32, time.Duration) (itelex.Peer, error) { return itelex.Peer{}, itelex.ErrNotFound }
	p, done := runLine(t, a)
	p.hear(t, "NR? ")
	p.typeText("99999\r\n")
	p.hear(t, "NP")
	wait(t, done)
}

// fakePeer is an i-Telex peer for the tests: it reads packets and
// keeps the text.
type fakePeer struct {
	conn net.Conn
	r    *bufio.Reader
	text chan string
	pkts chan itelex.Packet // the packets other than data and acknowledgements
}

// newFakePeer starts to read the packets of a connection.
func newFakePeer(conn net.Conn) *fakePeer {
	f := &fakePeer{conn: conn, r: bufio.NewReader(conn), text: make(chan string, 64), pkts: make(chan itelex.Packet, 16)}
	go func() {
		cur := 0
		for {
			pk, err := itelex.Read(f.r)
			if err != nil {
				close(f.pkts)
				return
			}
			switch pk.Type {
			case itelex.BaudotData:
				var s string
				s, cur = baudot.ITA2.Text(itelex.Flip(pk.Data), cur)
				f.text <- s
			case itelex.Acknowledge, itelex.Heartbeat:
			default:
				f.pkts <- pk
			}
		}
	}()
	return f
}

// send sends text as BaudotData.
func (f *fakePeer) send(text string) {
	codes, _ := baudot.ITA2.Code(text, 0)
	f.conn.Write(itelex.Append(nil, itelex.Packet{Type: itelex.BaudotData, Data: itelex.Flip(codes)}))
}

// expect waits for a packet of a type.
func (f *fakePeer) expect(t *testing.T, typ byte) itelex.Packet {
	t.Helper()
	for {
		select {
		case pk, ok := <-f.pkts:
			if !ok {
				t.Fatalf("connection closed, want type %d", typ)
			}
			if pk.Type == typ {
				return pk
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no packet of type %d", typ)
		}
	}
}

// read waits until the peer got want.
func (f *fakePeer) read(t *testing.T, want string) {
	t.Helper()
	var got string
	for !strings.Contains(got, want) {
		select {
		case s := <-f.text:
			got += s
		case <-time.After(15 * time.Second):
			t.Fatalf("the peer got %q, want %q", got, want)
		}
	}
}

// TestLineToITelex connects a teleprinter to an i-Telex peer with an
// extension.
func TestLineToITelex(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	a, _ := setup(t, Config{NoDirectory: true, Peers: map[string]string{"1234": ln.Addr().String()}})
	p, done := runLine(t, a)
	p.hear(t, "NR? ")
	p.typeText("1234-5\r\n")
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	f := newFakePeer(conn)
	if v := f.expect(t, itelex.Version); v.Data[0] != itelex.ProtocolVersion {
		t.Errorf("version %x", v.Data)
	}
	if d := f.expect(t, itelex.DirectDial); itelex.DecodeExtension(d.Data[0]) != "5" {
		t.Errorf("direct dial %x", d.Data)
	}
	conn.Write(itelex.Append(nil, itelex.VersionPacket("test")))
	f.send("RYRY 123")
	p.hear(t, "RYRY 123")
	p.typeText("GA+?")
	f.read(t, "GA+?")
	conn.Write(itelex.Append(nil, itelex.Packet{Type: itelex.End}))
	wait(t, done)
}

// dialIn connects to the listener and dials an extension.
func dialIn(t *testing.T, a *App, ext string) *fakePeer {
	t.Helper()
	conn, err := net.Dial("tcp", a.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	b, _ := itelex.EncodeExtension(ext)
	conn.Write(itelex.Append(itelex.Append(nil, itelex.VersionPacket("test")), itelex.Packet{Type: itelex.DirectDial, Data: []byte{b}}))
	f := newFakePeer(conn)
	f.expect(t, itelex.Version)
	return f
}

// TestIncomingToPhone sends a text from an i-Telex peer to a phone, and
// asks for the answerback.
func TestIncomingToPhone(t *testing.T) {
	t.Parallel()
	a, ch := setup(t, Config{Listen: "127.0.0.1:0", Number: "234200", NoDirectory: true,
		Inbox: map[string]string{"11": "sip:201"}})
	f := dialIn(t, a, "11")
	f.send("\x05")
	f.read(t, "234200 DPBX")
	f.send("HELLO\r\n")
	f.conn.Write(itelex.Append(nil, itelex.Packet{Type: itelex.End}))
	if m := next(t, ch); m.To != "sip:201" || m.Body != "HELLO" || m.From != "telex" {
		t.Errorf("message %+v", m)
	}
}

// TestIncomingUnknown dials an extension with no inbox.
func TestIncomingUnknown(t *testing.T) {
	t.Parallel()
	a, _ := setup(t, Config{Listen: "127.0.0.1:0", NoDirectory: true, Inbox: map[string]string{"11": "sip:201"}})
	f := dialIn(t, a, "12")
	if r := f.expect(t, itelex.Reject); string(r.Data) != itelex.RejectNoConn {
		t.Errorf("reject %q", r.Data)
	}
}

// TestIncomingASCII sends an email from an ASCII peer.
func TestIncomingASCII(t *testing.T) {
	t.Parallel()
	a, _ := setup(t, Config{Listen: "127.0.0.1:0", NoDirectory: true, Inbox: map[string]string{"*": "mailto:ann@example.com"}})
	mails := make(chan mailer.Message, 1)
	a.sendMail = func(_ context.Context, m mailer.Message) error { mails <- m; return nil }
	conn, err := net.Dial("tcp", a.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte("hi there\r\nNNNN"))
	got, _ := io.ReadAll(conn)
	if !strings.Contains(string(got), "OK") {
		t.Errorf("the peer got %q", got)
	}
	select {
	case m := <-mails:
		if m.To != "ann@example.com" || m.Text != "HI THERE\n" {
			t.Errorf("email %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no email")
	}
}

// TestIncomingToLine connects an i-Telex peer to a teleprinter line.
func TestIncomingToLine(t *testing.T) {
	t.Parallel()
	a, ch := setup(t, Config{Listen: "127.0.0.1:0", NoDirectory: true, Inbox: map[string]string{"": "line:sip:250"}})
	conn, err := net.Dial("tcp", a.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write(itelex.Append(nil, itelex.Packet{Type: itelex.DirectDial, Data: []byte{0}}))
	f := newFakePeer(conn)
	l := <-ch.legs
	p := newPrinter(t, l.d)
	f.send("ABC 42")
	p.hear(t, "ABC 42")
	p.typeText("XYZ")
	f.read(t, "XYZ")
	conn.Write(itelex.Append(nil, itelex.Packet{Type: itelex.End}))
	select {
	case <-l.hung:
	case <-time.After(10 * time.Second):
		t.Fatal("the line did not hang up")
	}
}

// TestConfig checks the defaults and the errors of the configuration.
func TestConfig(t *testing.T) {
	t.Parallel()
	c := Config{Number: "234200", Mail: map[string]string{"ann": "a@b"}, Peers: map[string]string{"1": "192.0.2.1:134/7"}}
	if err := c.defaults(); err != nil || c.Answerback != "234200 DPBX" || c.Mail["ANN"] != "a@b" || len(c.Directory) != 3 {
		t.Fatalf("%v %+v", err, c)
	}
	for _, bad := range []Config{
		{Text: "sip:201"},
		{Inbox: map[string]string{"123": "sip:201"}},
		{Peers: map[string]string{"x": "a:1"}},
		{Peers: map[string]string{"1": "nohost"}},
	} {
		if err := bad.defaults(); err == nil {
			t.Errorf("no error for %+v", bad)
		}
	}
	a := &App{cfg: c, log: slog.New(slog.DiscardHandler)}
	if p, ok := a.lookup("1"); !ok || p.Target() != "192.0.2.1:134" || p.Extension != "7" || !p.Baudot() {
		t.Errorf("fixed peer %+v", p)
	}
	a.cfg.Directory = []string{"tns.example"}
	a.query = func(server string, n uint32, _ time.Duration) (itelex.Peer, error) {
		if server != "tns.example:11811" || n != 4711 {
			t.Errorf("query %s %d", server, n)
		}
		return itelex.Peer{Type: 3, Host: "h", Port: 23}, nil
	}
	if p, ok := a.lookup("4711/02"); !ok || p.Extension != "02" || p.Baudot() {
		t.Errorf("number server %+v", p)
	}
}

// TestCleanText checks the text of a message.
func TestCleanText(t *testing.T) {
	t.Parallel()
	if got := cleanText("\r\n\r\nHELLO  \r\r\nWORLD\a\r\nNNNN\r\n"); got != "HELLO\nWORLD" {
		t.Errorf("got %q", got)
	}
}

package gsm

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/mobile/pdu"
	"github.com/D-Modem/pbx/service/guard"
)

func init() {
	// Short times, so that the tests run fast.
	reopenDelay = 50 * time.Millisecond
	pollActive = 50 * time.Millisecond
	pollDialing = 20 * time.Millisecond
	clipWait = 30 * time.Millisecond
	dialGrace = 100 * time.Millisecond
}

// sim is a simulated modem: it answers the AT commands of the channel,
// and has an audio port.
type sim struct {
	t     *testing.T
	audio chan net.Conn // the modem end of each audio port that opens

	mu      sync.Mutex
	conn    net.Conn            // the modem end of the AT port
	cmds    []string            // the commands, in order
	pin     string              // the PIN that the SIM card wants; "" for none
	stored  map[int]string      // stored SMS: index to PDU
	clcc    string              // the answer to AT+CLCC
	sent    []string            // the PDUs of AT+CMGS
	answers map[string][]string // more answers by command
	waits   map[string]chan struct{}
}

// newSim makes a simulated modem.
func newSim(t *testing.T) *sim {
	return &sim{t: t, audio: make(chan net.Conn, 4), stored: map[int]string{},
		answers: map[string][]string{}, waits: map[string]chan struct{}{}}
}

// open is the opener of the channel: "at" is the AT port and "audio"
// the audio port.
func (s *sim) open(path string) (io.ReadWriteCloser, error) {
	a, b := net.Pipe()
	switch path {
	case "at":
		s.mu.Lock()
		s.conn = b
		s.mu.Unlock()
		go s.serve(b)
	case "audio":
		s.audio <- b
	default:
		return nil, errors.New("no such port")
	}
	return a, nil
}

// send writes lines to the AT port, as URCs.
func (s *sim) send(lines ...string) {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	for _, l := range lines {
		c.Write([]byte("\r\n" + l + "\r\n"))
	}
}

// wait returns a channel that closes when the modem gets a command
// that starts with prefix.
func (s *sim) wait(prefix string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan struct{})
	s.waits[prefix] = ch
	return ch
}

// got waits for a command that starts with prefix.
func (s *sim) got(ch chan struct{}, what string) {
	s.t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		s.t.Fatalf("the modem got no %s; it got %q", what, s.commands())
	}
}

// commands returns the commands so far.
func (s *sim) commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.cmds...)
}

// serve answers the commands of one AT port.
func (s *sim) serve(c net.Conn) {
	r := bufio.NewReader(c)
	for {
		cmd, err := r.ReadString('\r')
		if err != nil {
			return
		}
		cmd = strings.TrimSpace(cmd)
		s.mu.Lock()
		s.cmds = append(s.cmds, cmd)
		for p, ch := range s.waits {
			if strings.HasPrefix(cmd, p) {
				close(ch)
				delete(s.waits, p)
			}
		}
		reply := s.reply(cmd)
		s.mu.Unlock()
		if strings.HasPrefix(cmd, "AT+CMGS=") {
			c.Write([]byte("\r\n> "))
			data, err := r.ReadString('\x1a')
			if err != nil {
				return
			}
			s.mu.Lock()
			s.sent = append(s.sent, strings.TrimSuffix(data, "\x1a"))
			s.mu.Unlock()
			reply = []string{"+CMGS: 1", "OK"}
		}
		for _, l := range reply {
			c.Write([]byte("\r\n" + l + "\r\n"))
		}
	}
}

// reply returns the answer to a command. s.mu is locked.
func (s *sim) reply(cmd string) []string {
	if a, ok := s.answers[cmd]; ok {
		return a
	}
	switch {
	case cmd == "AT+CPIN?":
		if s.pin != "" {
			return []string{"+CPIN: SIM PIN", "OK"}
		}
		return []string{"+CPIN: READY", "OK"}
	case strings.HasPrefix(cmd, "AT+CPIN="):
		if cmd == `AT+CPIN="`+s.pin+`"` {
			s.pin = ""
			return []string{"OK"}
		}
		return []string{"+CME ERROR: 16"}
	case cmd == "AT+CSQ":
		return []string{"+CSQ: 20,99", "OK"}
	case cmd == "AT+CMGL=4":
		var out []string
		for i := range 10 {
			if p, ok := s.stored[i]; ok {
				out = append(out, fmt.Sprintf("+CMGL: %d,0,,%d", i, len(p)/2-1), p)
			}
		}
		return append(out, "OK")
	case strings.HasPrefix(cmd, "AT+CMGD="):
		var i int
		fmt.Sscanf(cmd, "AT+CMGD=%d", &i)
		delete(s.stored, i)
		return []string{"OK"}
	case cmd == "AT+CLCC":
		if s.clcc == "" {
			return []string{"OK"}
		}
		return []string{s.clcc, "OK"}
	case cmd == "AT+CHUP":
		s.clcc = ""
		return []string{"OK"}
	}
	return []string{"OK"}
}

// set changes the state of the modem under its lock.
func (s *sim) set(f func(s *sim)) {
	s.mu.Lock()
	f(s)
	s.mu.Unlock()
}

// texts records the messages that the channel gives to users.
type texts struct {
	got  chan string
	mu   sync.Mutex
	fail bool
}

// SendText records a message, or fails.
func (x *texts) SendText(_ context.Context, target string, t module.Text) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.fail {
		return errors.New("phone offline")
	}
	x.got <- target + "|" + t.From + "|" + t.Body
	return nil
}

// next returns the next message.
func (x *texts) next(t *testing.T) string {
	t.Helper()
	select {
	case m := <-x.got:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
		return ""
	}
}

// router answers each call with a function.
type router struct {
	f func(ctx context.Context, c module.Call, dest string) error
}

func (r router) Route(ctx context.Context, c module.Call, dest string) error {
	return r.f(ctx, c, dest)
}

// start makes a channel with one modem on a simulated modem, and runs
// it until the test ends.
func start(t *testing.T, mc ModemConfig, s *sim, r module.Router) (*Channel, *texts) {
	t.Helper()
	mc.Name, mc.AT = "sim1", "at"
	x := &texts{got: make(chan string, 16)}
	c, err := newChannel(Config{Modems: []ModemConfig{mc}}, x, slog.New(slog.DiscardHandler), s.open)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Receive(ctx, r); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for !c.modems[0].up() {
		if time.Now().After(deadline) {
			t.Fatalf("the modem is not up; commands %q", s.commands())
		}
		time.Sleep(5 * time.Millisecond)
	}
	return c, x
}

// deliverPDU makes the hex SMS-DELIVER of a part that pdu.Encode made,
// from +15551234.
func deliverPDU(p pdu.Part) string {
	b, _ := hex.DecodeString(p.Hex)
	da := b[3:]
	rest := da[2+(int(da[0])+1)/2:]
	out := []byte{0x00, b[1]&0x40 | 0x04, 0x08, 0x91, 0x51, 0x55, 0x21, 0x43}
	out = append(out, rest[:2]...)
	out = append(out, 0x62, 0x21, 0x32, 0x01, 0x00, 0x00, 0x00)
	out = append(out, rest[2:]...)
	return strings.ToUpper(hex.EncodeToString(out))
}

// TestStart checks the start commands, the PIN and the commands of the
// profile.
func TestStart(t *testing.T) {
	s := newSim(t)
	s.pin = "1234"
	start(t, ModemConfig{Model: "quectel", PIN: "1234", Init: []string{"AT+EXTRA"}}, s, nil)
	cmds := strings.Join(s.commands(), " ")
	for _, want := range []string{"ATE0", "AT+CNMI=2,1,0,0,0", `AT+CPIN="1234"`, `AT+QURCCFG="urcport","usbat"`, "AT+EXTRA"} {
		if !strings.Contains(cmds, want) {
			t.Errorf("no %s in %s", want, cmds)
		}
	}
}

// TestPINOnce checks that a wrong PIN goes to the SIM card one time
// only.
func TestPINOnce(t *testing.T) {
	s := newSim(t)
	s.pin = "9999"
	x := &texts{got: make(chan string, 1)}
	c, err := newChannel(Config{Modems: []ModemConfig{{Name: "sim1", AT: "at", PIN: "1234"}}}, x, slog.New(slog.DiscardHandler), s.open)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	c.Receive(ctx, nil)
	n := 0
	for _, cmd := range s.commands() {
		if strings.HasPrefix(cmd, "AT+CPIN=") {
			n++
		}
	}
	if n != 1 || c.modems[0].up() {
		t.Fatalf("PIN sent %d times", n)
	}
}

// TestIncomingSMS checks that stored SMS go to the targets and are
// deleted, that a long SMS waits for its parts, and that a message
// stays when no target takes it.
func TestIncomingSMS(t *testing.T) {
	s := newSim(t)
	one, _ := pdu.Encode("+1", "Hello D-PBX", 0)
	long, _ := pdu.Encode("+1", strings.Repeat("x", 200)+"END", 9)
	s.set(func(s *sim) { s.stored[1] = deliverPDU(one[0]); s.stored[3] = deliverPDU(long[1]) })
	c, x := start(t, ModemConfig{SMSTo: []string{"sip:201"}}, s, nil)
	if m := x.next(t); m != "sip:201|+15551234|Hello D-PBX" {
		t.Fatalf("got %q", m)
	}
	// The first part of the long message comes.
	del := s.wait("AT+CMGD=3")
	s.set(func(s *sim) { s.stored[2] = deliverPDU(long[0]) })
	s.send("+CMTI: \"SM\",2")
	if m := x.next(t); m != "sip:201|+15551234|"+strings.Repeat("x", 200)+"END" {
		t.Fatalf("long: %q", m)
	}
	s.got(del, "AT+CMGD=3")
	// A phone that is offline: the message stays.
	x.mu.Lock()
	x.fail = true
	x.mu.Unlock()
	s.set(func(s *sim) { s.stored[4] = deliverPDU(one[0]) })
	list := s.wait("AT+CMGL")
	s.send("+CMTI: \"SM\",4")
	s.got(list, "AT+CMGL")
	list = s.wait("AT+CMGL")
	s.send("+CMTI: \"SM\",4")
	s.got(list, "AT+CMGL")
	s.mu.Lock()
	_, stays := s.stored[4]
	s.mu.Unlock()
	if !stays {
		t.Fatal("the modem deleted a message that no phone took")
	}
	// A reply goes out on the modem that got the SMS.
	c.modems = append(c.modems, &modem{cfg: ModemConfig{Name: "other"}}) // not up
	if err := c.SendText(context.Background(), "gsm:+15551234", module.Text{From: "201", Body: "hi"}); err != nil {
		t.Fatal(err)
	}
}

// TestSendSMS checks a long SMS in parts, and the senders.
func TestSendSMS(t *testing.T) {
	s := newSim(t)
	c, _ := start(t, ModemConfig{Senders: []string{"201"}}, s, nil)
	ctx := context.Background()
	body := strings.Repeat("Привет ", 20) // 140 characters: UCS-2 in 3 parts
	if err := c.SendText(ctx, "gsm:+15559876@sim1", module.Text{From: "201", Body: body}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	sent := append([]string(nil), s.sent...)
	cmds := strings.Join(s.cmds, " ")
	s.mu.Unlock()
	if len(sent) != 3 {
		t.Fatalf("%d parts", len(sent))
	}
	for _, p := range sent {
		if !strings.Contains(cmds, fmt.Sprintf("AT+CMGS=%d", len(p)/2-1)) {
			t.Errorf("no AT+CMGS with the length of %s", p)
		}
	}
	if err := c.SendText(ctx, "gsm:+15559876", module.Text{From: "202", Body: "x"}); !errors.Is(err, module.ErrTextForbidden) {
		t.Errorf("sender 202: %v", err)
	}
	if err := c.SendText(ctx, "gsm:+15559876@nope", module.Text{From: "201", Body: "x"}); !errors.Is(err, module.ErrNoText) {
		t.Errorf("no modem: %v", err)
	}
}

// TestUSSD checks a USSD dialogue: the request, a menu, the reply and
// the last answer.
func TestUSSD(t *testing.T) {
	s := newSim(t)
	c, x := start(t, ModemConfig{}, s, nil)
	ctx := context.Background()
	req := s.wait(`AT+CUSD=1,"*100#",15`)
	if err := c.SendText(ctx, "gsm:*100#", module.Text{From: "201", ReplyTo: "sip:201"}); err != nil {
		t.Fatal(err)
	}
	s.got(req, "the USSD request")
	s.send(`+CUSD: 1,"1. Balance 2. Data",15`)
	if m := x.next(t); m != "sip:201|*100#|1. Balance 2. Data" {
		t.Fatalf("menu: %q", m)
	}
	reply := s.wait(`AT+CUSD=1,"1",15`)
	if err := c.SendText(ctx, "gsm:*100#", module.Text{From: "201", ReplyTo: "sip:201", Body: "1"}); err != nil {
		t.Fatal(err)
	}
	s.got(reply, "the USSD reply")
	s.send(`+CUSD: 0,"00420061006C00200035",72`)
	if m := x.next(t); m != "sip:201|*100#|Bal 5" {
		t.Fatalf("answer: %q", m)
	}
	s.send(`+CUSD: 2`)
	if m := x.next(t); !strings.Contains(m, "ended the USSD session") {
		t.Fatalf("end: %q", m)
	}
}

// pcm makes 20 ms of 16-bit samples of one value.
func pcm(v int16) []byte {
	b := make([]byte, frameBytes)
	for i := 0; i < len(b); i += 2 {
		binary.LittleEndian.PutUint16(b[i:], uint16(v))
	}
	return b
}

// checkAudio sends a frame in each direction between a leg and the
// audio port of the modem.
func checkAudio(t *testing.T, l module.Leg, port net.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go port.Write(pcm(1000))
	f, err := l.Media().ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Payload) != 160 || f.Format != media.G711u20 || f.Payload[0] != g711.EncodeULaw(1000) {
		t.Fatalf("frame %d bytes, %v", len(f.Payload), f.Format)
	}
	f.Release()
	out := media.NewFrame(media.G711u20, 160)
	for i := range out.Payload {
		out.Payload[i] = g711.EncodeULaw(-2000)
	}
	errs := make(chan error, 1)
	go func() { errs <- l.Media().WriteFrame(ctx, out) }()
	buf := make([]byte, frameBytes)
	if _, err := io.ReadFull(port, buf); err != nil {
		t.Fatal(err)
	}
	if v := int16(binary.LittleEndian.Uint16(buf)); v != g711.DecodeULaw(g711.EncodeULaw(-2000)) {
		t.Fatalf("sample %d", v)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
}

// TestOutgoingCall checks a call through a SIMCom modem: the answer,
// the audio both ways, DTMF and the hang up.
func TestOutgoingCall(t *testing.T) {
	s := newSim(t)
	c, _ := start(t, ModemConfig{Model: "simcom", Audio: "audio"}, s, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	atd := s.wait("ATD+15559876;")
	type result struct {
		l   module.Leg
		err error
	}
	res := make(chan result, 1)
	go func() {
		l, err := c.Dial(ctx, "gsm:+15559876", module.DialOptions{})
		res <- result{l, err}
	}()
	s.got(atd, "ATD")
	s.set(func(s *sim) { s.clcc = `+CLCC: 1,0,3,0,0,"+15559876",145` }) // alerting
	time.Sleep(60 * time.Millisecond)
	if _, err := c.Dial(ctx, "gsm:+15550000@sim1", module.DialOptions{}); err == nil {
		t.Fatal("a second call on a busy modem")
	}
	pcmreg := s.wait("AT+CPCMREG=1")
	s.set(func(s *sim) { s.clcc = `+CLCC: 1,0,0,0,0,"+15559876",145` }) // active
	r := <-res
	if r.err != nil {
		t.Fatal(r.err)
	}
	s.got(pcmreg, "AT+CPCMREG=1")
	port := <-s.audio
	checkAudio(t, r.l, port)

	vts := s.wait("AT+VTS=5")
	ev := media.NewFrame(media.G711u20, 0)
	ev.Payload = media.Event{Code: 5, End: true, Duration: 800}.Append(ev.Payload)
	ev.Event, ev.Timestamp = true, 4000
	r.l.Media().WriteFrame(ctx, ev)
	s.got(vts, "AT+VTS")

	end := s.wait("AT+CPCMREG=0")
	r.l.Hangup(ctx, 16)
	s.got(end, "AT+CPCMREG=0")
	if !strings.Contains(strings.Join(s.commands(), " "), "AT+CHUP") {
		t.Fatal("no AT+CHUP")
	}
	if _, err := r.l.Media().ReadFrame(ctx); err == nil {
		t.Fatal("audio after the hang up")
	}
}

// TestBusy checks the cause of a busy number.
func TestBusy(t *testing.T) {
	s := newSim(t)
	s.answers["ATD5551234;"] = []string{"BUSY"}
	c, _ := start(t, ModemConfig{Audio: "audio"}, s, nil)
	_, err := c.Dial(context.Background(), "gsm:5551234", module.DialOptions{})
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 17 {
		t.Fatalf("%v", err)
	}
	if !c.modems[0].idle() {
		t.Fatal("the modem is not free after a busy call")
	}
}

// TestIncomingCall checks an incoming call through a Quectel modem: the
// number of +CLIP, the answer, the audio and the hang up of the far end.
func TestIncomingCall(t *testing.T) {
	s := newSim(t)
	calls := make(chan module.Call, 1)
	ended := make(chan error, 1)
	r := router{func(ctx context.Context, c module.Call, dest string) error {
		if dest != "s" || c.Caller() != (guard.Caller{User: "+15551234", Trunk: "sim1", Context: "incoming"}) {
			t.Errorf("dest %q, caller %+v", dest, c.Caller())
		}
		if err := c.SetMode(media.ModeData); err == nil {
			t.Error("data mode is accepted")
		}
		if err := c.Answer(ctx); err != nil {
			return err
		}
		calls <- c
		<-ctx.Done()
		ended <- ctx.Err()
		return nil
	}}
	_, _ = start(t, ModemConfig{Model: "quectel", Audio: "audio"}, s, r)
	ata := s.wait("ATA")
	s.set(func(s *sim) { s.clcc = `+CLCC: 1,1,4,0,0,"+15551234",145` })
	s.send("RING", `+CLIP: "+15551234",145,,,,0`)
	s.got(ata, "ATA")
	s.set(func(s *sim) { s.clcc = `+CLCC: 1,1,0,0,0,"+15551234",145` })
	cmds := strings.Join(s.commands(), " ")
	if !strings.Contains(cmds, "AT+QPCMV=1,0 ATA") {
		t.Errorf("no AT+QPCMV=1,0 before ATA: %s", cmds)
	}
	call := <-calls
	checkAudio(t, call, <-s.audio)
	s.set(func(s *sim) { s.clcc = "" })
	s.send("NO CARRIER")
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the route did not end")
	}
}

// TestMissedCall checks that a caller who hangs up before the answer
// ends the route, with no NO CARRIER from the modem.
func TestMissedCall(t *testing.T) {
	s := newSim(t)
	routed := make(chan struct{})
	r := router{func(ctx context.Context, c module.Call, dest string) error {
		close(routed)
		<-ctx.Done()
		return ctx.Err()
	}}
	c, _ := start(t, ModemConfig{Audio: "audio"}, s, r)
	s.set(func(s *sim) { s.clcc = `+CLCC: 1,1,4,0,0,"+15551234",145` })
	s.send("RING")
	<-routed
	s.set(func(s *sim) { s.clcc = "" })
	deadline := time.Now().Add(5 * time.Second)
	for !c.modems[0].idle() {
		if time.Now().After(deadline) {
			t.Fatal("the call did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestConfig checks the errors of the configuration.
func TestConfig(t *testing.T) {
	for _, cfg := range []Config{
		{Modems: []ModemConfig{{Name: "", AT: "at"}}},
		{Modems: []ModemConfig{{Name: "a"}}},
		{Modems: []ModemConfig{{Name: "a", AT: "at"}, {Name: "a", AT: "at2"}}},
		{Modems: []ModemConfig{{Name: "a", AT: "at", Model: "nokia"}}},
		{Modems: []ModemConfig{{Name: "a", AT: "at", Law: "linear"}}},
	} {
		if _, err := New(cfg, nil, nil); err == nil {
			t.Errorf("%+v is accepted", cfg)
		}
	}
	if _, err := New(Config{Modems: []ModemConfig{{Name: "a", AT: "/dev/null"}}}, nil, nil); err != nil {
		t.Fatal(err)
	}
}

// TestChunks checks the cut of long texts at character boundaries.
func TestChunks(t *testing.T) {
	got := chunks("aéé", 2)
	if len(got) != 3 || got[0] != "a" || got[1] != "é" || got[2] != "é" {
		t.Fatalf("%q", got)
	}
}

func BenchmarkAudio(b *testing.B) {
	a := newAudio(media.G711u20, make(chan struct{}), func(byte) {})
	r, w := io.Pipe()
	a.start(struct {
		io.Reader
		io.Writer
		io.Closer
	}{r, io.Discard, r})
	go func() {
		buf := pcm(1000)
		for {
			if _, err := w.Write(buf); err != nil {
				return
			}
		}
	}()
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		f, _ := a.ReadFrame(ctx)
		a.WriteFrame(ctx, f) // the frame goes back: decode and write
	}
	r.Close()
}

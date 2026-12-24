package hotel

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

// fakeMitelPMS is the hotel software at the other end of a Mitel link
// in a test.
type fakeMitelPMS struct {
	t      *testing.T
	c      net.Conn
	tokens chan mitelToken
}

// next returns the next token from D-PBX.
func (p *fakeMitelPMS) next() mitelToken {
	p.t.Helper()
	select {
	case tok := <-p.tokens:
		return tok
	case <-time.After(2 * time.Second):
		p.t.Fatal("no token from D-PBX")
	}
	return mitelToken{}
}

// send makes one transmission to D-PBX, ENQ then the text, and returns
// the answer to the text.
func (p *fakeMitelPMS) send(text string) byte {
	p.t.Helper()
	p.c.Write([]byte{enq})
	if got := p.next(); got.b != ack {
		p.t.Fatalf("answer to ENQ: %+v", got)
	}
	return p.text(text)
}

// text sends a text without an ENQ, and returns the answer.
func (p *fakeMitelPMS) text(text string) byte {
	p.t.Helper()
	p.c.Write(append(append([]byte{stx}, text...), etx))
	return p.next().b
}

// accept takes one transmission from D-PBX: it answers the ENQ, reads
// the text, and answers it with reply.
func (p *fakeMitelPMS) accept(reply byte) string {
	p.t.Helper()
	if got := p.next(); got.b != enq {
		p.t.Fatalf("want ENQ, got %+v", got)
	}
	p.c.Write([]byte{ack})
	got := p.next()
	if got.b != 0 {
		p.t.Fatalf("want a text, got %+v", got)
	}
	p.c.Write([]byte{reply})
	return got.text
}

// startMitel runs a Mitel driver on a free port, connects a fake PMS,
// and takes the RQINZ of the first connection. Events go to the
// channel.
func startMitel(t *testing.T, cfg Mitel) (*mitelDriver, *fakeMitelPMS, chan Event) {
	t.Helper()
	cfg.Listen = "127.0.0.1:0"
	d, err := newMitelDriver(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	d.times = mitelTimes{answer: 300 * time.Millisecond, busy: 50 * time.Millisecond}
	d.now = func() time.Time { return time.Date(2026, 12, 24, 22, 0, 0, 0, time.UTC) }
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	events := make(chan Event, 16)
	go d.Run(ctx, func(e Event) { events <- e })
	var addr net.Addr
	for range 100 {
		d.mu.Lock()
		addr = d.addr
		d.mu.Unlock()
		if addr != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c, err := net.Dial("tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	p := &fakeMitelPMS{t: t, c: c, tokens: make(chan mitelToken, 16)}
	go readMitel(c, p.tokens)
	if e := <-events; e.Kind != EventLink {
		t.Fatalf("first event %+v, want the link", e)
	}
	if got := p.accept(ack); got != "RQINZ     " {
		t.Fatalf("first message %q, want RQINZ", got)
	}
	return d, p, events
}

// TestMitelFromPMS checks the messages of the PMS: each known message
// gets an ACK and its event, an unknown one gets a NAK, and the PMS can
// send the text again after a NAK without an ENQ.
func TestMitelFromPMS(t *testing.T) {
	_, p, events := startMitel(t, Mitel{})
	cases := []struct {
		text string
		want Event
	}{
		{"CHK1 101  ", Event{Kind: EventCheckIn, Room: "101", Guest: Guest{Reservation: mitelReservation}}},
		{"NAM1 Smith,Joe            101  ", Event{Kind: EventChange, Room: "101", Guest: Guest{Name: "Joe Smith"}}},
		{"NAM4 Smith,Joe            101   102  ", Event{Kind: EventChange, Room: "102", Guest: Guest{Name: "Joe Smith"}}},
		{"MW 1   101", Event{Kind: EventRoom, Room: "101", Lamp: boolPtr(true)}},
		{"DND0 101  ", Event{Kind: EventRoom, Room: "101", DND: boolPtr(false)}},
		{"RST2 101  ", Event{Kind: EventRoom, Room: "101", COS: COSAll}},
		{"LNG1  101  ", Event{Kind: EventChange, Room: "101", Guest: Guest{Language: "FR"}}},
		{"WKP0630101  ", Event{Kind: EventWakeSet, Room: "101", Wake: time.Date(2026, 12, 25, 6, 30, 0, 0, time.UTC)}},
		{"WKP2330101  ", Event{Kind: EventWakeSet, Room: "101", Wake: time.Date(2026, 12, 24, 23, 30, 0, 0, time.UTC)}},
		{"WKP    101  ", Event{Kind: EventWakeClear, Room: "101"}},
		{"CHK0 101  ", Event{Kind: EventCheckOut, Room: "101"}},
	}
	for _, c := range cases {
		if got := p.send(c.text); got != ack {
			t.Fatalf("%q: answer %#x, want ACK", c.text, got)
		}
		e := <-events
		if e.Kind != c.want.Kind || e.Room != c.want.Room || e.Guest != c.want.Guest || e.COS != c.want.COS || !e.Wake.Equal(c.want.Wake) ||
			!samePtr(e.Lamp, c.want.Lamp) || !samePtr(e.DND, c.want.DND) {
			t.Errorf("%q: event %+v, want %+v", c.text, e, c.want)
		}
	}
	// Accepted with no event: are you there, the department, a general reset.
	for _, text := range []string{"AREYUTHERE", "DPT1 Mitel      101  ", "GRS       ", "END       "} {
		if got := p.send(text); got != ack {
			t.Errorf("%q: answer %#x, want ACK", text, got)
		}
	}
	// An unknown message, then the same transmission again with a good text.
	if got := p.send("XYZ1 101  "); got != nak {
		t.Fatalf("unknown message: answer %#x, want NAK", got)
	}
	if got := p.text("MW 0 101  "); got != ack {
		t.Fatalf("text again after the NAK: answer %#x, want ACK", got)
	}
	if e := <-events; e.Lamp == nil || *e.Lamp {
		t.Errorf("lamp after the retry: %+v", e)
	}
	select {
	case e := <-events:
		t.Errorf("unexpected event %+v", e)
	default:
	}
}

// samePtr tells if two optional flags are equal.
func samePtr(a, b *bool) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// TestMitelToPMS checks the messages to the PMS: a call charge and a
// maid status, the busy PMS (NAK to the ENQ), a minibar charge that
// the protocol cannot carry, and a text that the PMS refuses 6 times.
func TestMitelToPMS(t *testing.T) {
	d, p, _ := startMitel(t, Mitel{})
	ctx := context.Background()

	done := make(chan error, 1)
	go func() { done <- d.Post(ctx, Posting{Room: "101", Kind: ChargeCall, Amount: 1230}) }()
	if got := p.accept(ack); got != "MR 0001101  " {
		t.Errorf("call charge %q", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	go func() { done <- d.Maid(ctx, "101", 3, "maid") }()
	if got := p.next(); got.b != enq {
		t.Fatalf("want ENQ, got %+v", got)
	}
	p.c.Write([]byte{nak}) // busy: D-PBX asks again
	if got := p.accept(ack); got != "STS8 101  " {
		t.Errorf("maid status %q, want vacant and clean", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if err := d.Post(ctx, Posting{Room: "101", Kind: ChargeMinibar}); !errors.Is(err, ErrRefused) {
		t.Errorf("minibar: %v, want ErrRefused", err)
	}

	go func() { done <- d.Maid(ctx, "101", 4, "") }()
	for range 6 {
		p.accept(nak)
	}
	if err := <-done; !errors.Is(err, ErrRefused) {
		t.Errorf("6 NAKs: %v, want ErrRefused", err)
	}
}

// TestMitelUnits checks "units": "cents", the length of the extension,
// and the configuration errors.
func TestMitelUnits(t *testing.T) {
	d, p, _ := startMitel(t, Mitel{Units: "cents", ExtLen: 7})
	done := make(chan error, 1)
	go func() {
		done <- d.Post(context.Background(), Posting{Room: "1203", Kind: ChargeCall, Amount: 1234})
	}()
	if got := p.accept(ack); got != "MR 01231203   " {
		t.Errorf("charge in cents %q", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Mitel{{ExtLen: 4}, {Units: "euros"}, {Restrictions: map[string]string{"6": "1"}}, {Allow: []string{"x"}}} {
		if _, err := newMitelDriver(bad, slog.Default()); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

// TestMitelAllow checks that a PMS from a network that is not allowed
// is disconnected.
func TestMitelAllow(t *testing.T) {
	d, err := newMitelDriver(Mitel{Listen: "127.0.0.1:0", Allow: []string{"192.0.2.0/24"}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Run(ctx, func(Event) {})
	var addr net.Addr
	for range 100 {
		d.mu.Lock()
		addr = d.addr
		d.mu.Unlock()
		if addr != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c, err := net.Dial("tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("the connection stayed open")
	}
	if d.Alive() {
		t.Error("alive with a refused PMS")
	}
}

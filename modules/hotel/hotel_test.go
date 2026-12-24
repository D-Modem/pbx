package hotel

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/modules/wakeup"
	"github.com/D-Modem/pbx/service/billing"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/lcr"
)

// host is a module.Host with a configuration and the settings of the
// users (module.Features).
type host struct {
	cfg Config
	mu  sync.Mutex
	f   map[string]module.UserFeatures
}

func (h *host) Logger() *slog.Logger { return slog.New(slog.DiscardHandler) }

// Decode copies the configuration through JSON, as the switch does.
func (h *host) Decode(v any) error {
	b, _ := json.Marshal(h.cfg)
	return json.Unmarshal(b, v)
}

func (h *host) UserFeatures(_ context.Context, user string) (module.UserFeatures, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.f[user], nil
}

func (h *host) SetUserFeatures(_ context.Context, user string, f module.UserFeatures) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.f[user] = f
	return nil
}

// dnd tells if a user has do not disturb.
func (h *host) dnd(user string) bool {
	f, _ := h.UserFeatures(context.Background(), user)
	return f.DND
}

// newApp provisions app.hotel with its file in a new folder.
func newApp(t *testing.T, cfg Config) (*App, *host) {
	t.Helper()
	cfg.File = filepath.Join(t.TempDir(), "hotel.json")
	h := &host{cfg: cfg, f: map[string]module.UserFeatures{}}
	a := new(App)
	if err := a.Provision(h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, h
}

// room returns the state of one room.
func room(a *App, number string) Room {
	for _, r := range a.Rooms() {
		if r.Number == number {
			return r
		}
	}
	return Room{}
}

// TestRecords encodes and reads records, with bytes outside the
// frames.
func TestRecords(t *testing.T) {
	r := newRecord("GI", "RN", "101", "GN", "Smith|Ann", "SF", "")
	if got := string(r.encode()); got != "\x02GI|RN101|GNSmithAnn|SF|\x03" {
		t.Fatalf("encode %q", got)
	}
	stream := "\x06garbage\x02LS|DA261224|TI083000|\x03Z\x02GI|RN101|GNSmith|SF|\x03\x02x\x02LA|\x03"
	var got []string
	err := readRecords(strings.NewReader(stream), func(r record) { got = append(got, r.ID+":"+r.Fields["RN"]+r.Fields["DA"]) })
	if strings.Join(got, ",") != "LS:261224,GI:101,LA:" || err == nil {
		t.Errorf("records %v, err %v", got, err)
	}
	gi, _ := parseRecord("GI|RN101|SF|")
	if !gi.has("SF") || gi.has("GN") {
		t.Errorf("has: %+v", gi)
	}
	at, ok := parseStamp(newRecord("WR", "DA", "261224", "TI", "070000"), time.UTC)
	if !ok || !at.Equal(time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("parseStamp %v %v", at, ok)
	}
}

// TestRooms checks in, sets the class of service and the maid status,
// adds charges, and checks out, with no PMS.
func TestRooms(t *testing.T) {
	a, h := newApp(t, Config{
		Rooms:    []string{"101", "102", "20"},
		Contexts: map[string]string{"0": "room-internal", "3": "room-all"},
		Minibar:  map[string]Item{"1450": {Name: "Water", Price: 2.5}},
	})
	ctx := context.Background()
	if rooms := a.Rooms(); len(rooms) != 3 || rooms[0].Number != "20" || rooms[2].Number != "102" {
		t.Fatalf("rooms %+v", rooms)
	}
	if c, ok := a.UserContext("101"); !ok || c != "room-internal" {
		t.Errorf("vacant room: %q %v", c, ok)
	}
	if _, ok := a.UserContext("201"); ok {
		t.Error("a user that is not a room has a context")
	}
	if err := a.AddMinibar("101", "1450", 1); err == nil {
		t.Error("a charge to a vacant room")
	}
	h.SetUserFeatures(ctx, "101", module.UserFeatures{DND: true, ForwardAll: "555"})
	if err := a.CheckIn(ctx, "101", Guest{Name: "Ann Smith", Language: "EN"}, false); err != nil {
		t.Fatal(err)
	}
	if h.dnd("101") {
		t.Error("the check-in did not clear the settings of the last guest")
	}
	if c, _ := a.UserContext("101"); c != "room-all" {
		t.Errorf("guest context %q", c)
	}
	if err := a.CheckIn(ctx, "999", Guest{Name: "X"}, false); err != ErrNoRoom {
		t.Errorf("check-in to no room: %v", err)
	}
	if err := a.SetCOS("101", "2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.UserContext("101"); ok {
		t.Error("a class of service with no context changes the context")
	}
	if a.SetCOS("101", "7") == nil || a.SetMaid("101", 9, "") == nil {
		t.Error("a bad class of service or maid status is accepted")
	}
	if err := a.SetMaid("101", 4, "maid1"); err != nil {
		t.Fatal(err)
	}
	if err := a.AddMinibar("101", "1450", 2); err != nil {
		t.Fatal(err)
	}
	if a.AddMinibar("101", "9999", 1) == nil {
		t.Error("an article that is not in the minibar")
	}
	now := time.Now()
	a.RecordCall(module.CallRecord{Src: "101", Authenticated: true, Peer: "sip:+15551234567@pstn", Started: now, Answered: now, Ended: now.Add(90 * time.Second)})
	a.RecordCall(module.CallRecord{Src: "101", Authenticated: true, Peer: "sip:102", Started: now, Answered: now, Ended: now.Add(time.Minute)})
	r := room(a, "101")
	if r.Guest != "Ann Smith" || r.Maid != 4 || len(r.Charges) != 2 || r.Charges[0].Amount != 5000 || r.Charges[1].Text != "+15551234567" || r.Charges[1].Talk != 90*time.Second {
		t.Fatalf("room %+v", r)
	}
	charges, err := a.CheckOut(ctx, "101")
	if err != nil || len(charges) != 2 {
		t.Fatalf("check-out: %v %v", charges, err)
	}
	if r := room(a, "101"); r.Occupied() || r.COS != "0" || r.Maid != 4 || len(r.Charges) != 0 {
		t.Errorf("after check-out: %+v", r)
	}

	// A restart keeps the rooms.
	b := new(App)
	if err := b.Provision(&host{cfg: a.cfg, f: map[string]module.UserFeatures{}}); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if r := room(b, "101"); r.Maid != 4 {
		t.Errorf("after a restart: %+v", r)
	}
}

// TestFeatureCode sets the maid status and adds a minibar charge from
// the room phone.
func TestFeatureCode(t *testing.T) {
	a, _ := newApp(t, Config{Rooms: []string{"101"}, Minibar: map[string]Item{"7": {Name: "Soda", Price: 1}}})
	a.CheckIn(context.Background(), "101", Guest{Name: "Ann"}, false)
	for _, args := range [][]string{{"maid", "2"}, {"minibar", "7*3"}} {
		c := moduletest.NewMediaCall()
		c.From = &guard.Caller{Authenticated: true, User: "101"}
		if err := a.Run(context.Background(), c, args); err != nil || c.Cause != 16 || !c.Answered {
			t.Fatalf("%v: %v cause %d", args, err, c.Cause)
		}
	}
	if r := room(a, "101"); r.Maid != 2 || len(r.Charges) != 1 || r.Charges[0].Count != 3 || r.Charges[0].Amount != 3000 {
		t.Errorf("room %+v", r)
	}
	c := moduletest.NewMediaCall()
	c.From = &guard.Caller{User: "+15550001111", Trunk: "pstn"}
	if a.Run(context.Background(), c, []string{"maid", "1"}); c.Cause != 21 {
		t.Errorf("a call from a trunk: cause %d", c.Cause)
	}
}

// fakeWaker keeps the wake-up calls of the hotel.
type fakeWaker struct {
	mu    sync.Mutex
	calls []wakeup.Call
	hook  func(wakeup.Result)
}

func (w *fakeWaker) Add(c wakeup.Call) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	c.ID = "w" + string(rune('0'+len(w.calls)))
	w.calls = append(w.calls, c)
	return c.ID, nil
}

func (w *fakeWaker) Remove(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, c := range w.calls {
		if c.ID == id {
			w.calls = append(w.calls[:i], w.calls[i+1:]...)
			return true
		}
	}
	return false
}

func (w *fakeWaker) Calls() []wakeup.Call {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]wakeup.Call(nil), w.calls...)
}

func (w *fakeWaker) SetResultHook(f func(wakeup.Result)) { w.hook = f }

// pms is the other end of the FIAS link in a test.
type pms struct {
	t     *testing.T
	ready chan net.Conn // gives the connection once
	conn  net.Conn      // the connection, after ready
	recs  chan record
}

// newPMS listens on a local port and returns the PMS and its address.
func newPMS(t *testing.T) (*pms, string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &pms{t: t, ready: make(chan net.Conn, 1), recs: make(chan record, 100)}
	go func() {
		c, err := ln.Accept()
		ln.Close()
		if err != nil {
			return
		}
		p.ready <- c
		readRecords(c, func(r record) { p.recs <- r })
	}()
	t.Cleanup(func() {
		if p.conn != nil {
			p.conn.Close()
		}
	})
	return p, ln.Addr().String()
}

// send writes records to D-PBX.
func (p *pms) send(recs ...string) {
	if p.conn == nil {
		p.conn = <-p.ready
	}
	var b bytes.Buffer
	for _, r := range recs {
		b.WriteByte(stx)
		b.WriteString(r)
		b.WriteByte(etx)
	}
	p.conn.Write(b.Bytes())
}

// expect waits for the next record with the ID, and skips the others.
func (p *pms) expect(id string) record {
	p.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case r := <-p.recs:
			if r.ID == id {
				return r
			}
		case <-deadline:
			p.t.Fatalf("no %s record", id)
		}
	}
}

// waitFor waits until cond is true.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// TestFIAS runs the link with a fake PMS: the link start, a check-in, do
// not disturb, a wake-up call and its answer, the maid status, a
// posting and its answer, a room move and a check-out.
func TestFIAS(t *testing.T) {
	p, addr := newPMS(t)
	a, h := newApp(t, Config{Rooms: []string{"101"}, Minibar: map[string]Item{"1450": {Name: "Water"}}, FIAS: &FIAS{Addr: addr, Charges: true}})
	w := &fakeWaker{}
	a.SetWaker(w)

	p.send("LS|DA261224|TI080000|")
	if ld := p.expect("LD"); ld.Fields["IF"] != "PB" || ld.Fields["V#"] == "" {
		t.Errorf("LD %+v", ld)
	}
	if lr := p.expect("LR"); lr.Fields["RI"] != "GI" {
		t.Errorf("first LR %+v", lr)
	}
	p.expect("LA")
	p.send("LA|DA261224|TI080001|")
	waitFor(t, "the link is active", a.Linked)

	p.send("GI|RN102|G#555|GNSmith|GLEN|CS2|", "RE|RN102|DNY|MLY|", "WR|RN102|DA261225|TI070000|")
	waitFor(t, "the check-in, DND and the wake-up", func() bool { return len(w.Calls()) == 1 && h.dnd("102") })
	if r := room(a, "102"); r.Guest != "Smith" || r.Reservation != "555" || r.COS != "2" || !r.DND || !r.Message {
		t.Errorf("room %+v", r)
	}
	if c := w.Calls()[0]; c.User != "102" || c.Tag != "hotel" || c.At.Hour() != 7 {
		t.Errorf("wake-up %+v", c)
	}
	w.hook(wakeup.Result{ID: w.Calls()[0].ID, User: "102", Tag: "hotel", Result: wakeup.ResultNoAnswer})
	if wa := p.expect("WA"); wa.Fields["RN"] != "102" || wa.Fields["AS"] != "NR" || wa.Fields["DA"] != "261225" || wa.Fields["TI"] != "070000" {
		t.Errorf("WA %+v", wa)
	}

	a.SetMaid("102", 2, "maid1")
	if re := p.expect("RE"); re.Fields["RS"] != "2" || re.Fields["ID"] != "maid1" {
		t.Errorf("RE %+v", re)
	}
	a.AddMinibar("102", "1450", 2)
	ps := p.expect("PS")
	if ps.Fields["PT"] != "M" || ps.Fields["MA"] != "1450" || ps.Fields["M#"] != "2" || ps.Fields["P#"] != "1" {
		t.Errorf("PS %+v", ps)
	}
	p.send("PA|RN102|ASOK|P#1|")
	waitFor(t, "the posting", func() bool { r := room(a, "102"); return len(r.Charges) == 1 && r.Charges[0].Posted })
	now := time.Now()
	a.RecordCall(module.CallRecord{Src: "102", Authenticated: true, Peer: "sip:+15551234567@pstn", Started: now, Answered: now, Ended: now.Add(3*time.Minute + 45*time.Second)})
	if ps := p.expect("PS"); ps.Fields["PT"] != "T" || ps.Fields["DD"] != "15551234567" || ps.Fields["DU"] != "000345" || ps.Fields["P#"] != "2" {
		t.Errorf("call PS %+v", ps)
	}
	p.send("PA|RN102|ASOK|P#2|")

	p.send("GC|RN101|RO102|G#555|GNSmith|")
	waitFor(t, "the room move", func() bool { return room(a, "101").Guest == "Smith" && !room(a, "102").Occupied() })
	if len(room(a, "101").Charges) != 2 {
		t.Errorf("the charges did not move: %+v", room(a, "101"))
	}
	p.send("GO|RN101|G#555|")
	waitFor(t, "the check-out", func() bool { return !room(a, "101").Occupied() })
}

// TestPMSConfig checks the "pms" setting: the type selects the driver,
// and a wrong type or an unknown key is an error.
func TestPMSConfig(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for _, bad := range []string{`{"type":"nope"}`, `{"type":"fias"}`, `{"type":"fias","addr":"x:1","adr":"y"}`, `[1]`} {
		if _, err := (&Config{PMS: json.RawMessage(bad)}).driver(log); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
	d, err := (&Config{PMS: json.RawMessage(`{"type":"fias","addr":"10.0.0.5:5010"}`)}).driver(log)
	if _, ok := d.(*fiasDriver); !ok || err != nil {
		t.Errorf("fias: %T %v", d, err)
	}
	if err := (&Config{Calls: "pbx"}).defaults(); err == nil {
		t.Error(`"calls": "pbx" with no rates: no error`)
	}
}

// TestDirectCharge prices a call with the rates of the app, and checks
// the direct charge (PT C) with the total in cents.
func TestDirectCharge(t *testing.T) {
	p, addr := newPMS(t)
	rates := &billing.Config{Rates: []lcr.Rate{{Prefix: "1", Rate: 0.10}}, Minimum: 60, Increment: 60}
	a, _ := newApp(t, Config{Rooms: []string{"101"}, PMS: json.RawMessage(`{"type":"fias","addr":"` + addr + `"}`), Calls: CallsPBX, Rates: rates})
	p.send("LS|")
	p.expect("LA")
	p.send("LA|")
	waitFor(t, "the link is active", a.Linked)
	a.CheckIn(context.Background(), "101", Guest{Name: "Lee"}, false)
	now := time.Now()
	a.RecordCall(module.CallRecord{Src: "101", Authenticated: true, Peer: "sip:+15551234567@pstn", Started: now, Answered: now, Ended: now.Add(150 * time.Second)})
	ps := p.expect("PS")
	if ps.Fields["PT"] != "C" || ps.Fields["TA"] != "30" || ps.Fields["DD"] != "15551234567" || ps.Fields["DU"] != "000230" {
		t.Errorf("PS %+v, want 3 minutes at 0.10: TA 30", ps)
	}
	if c := room(a, "101").Charges; len(c) != 1 || c[0].Amount != 300 {
		t.Errorf("charges %+v", c)
	}
}

// TestOldPostings reads a posting that an older version kept as FIAS
// fields.
func TestOldPostings(t *testing.T) {
	at := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	got := fieldsPosting(map[string]string{"RN": "101", "PT": "T", "DD": "15551234567", "DU": "000345", "P#": "7"}, "101", at)
	want := Posting{Seq: 7, Room: "101", Time: at, Kind: ChargeCall, Number: "15551234567", Text: "15551234567", Talk: 225 * time.Second}
	if got != want {
		t.Errorf("call %+v", got)
	}
	if r := postingRecord(got); r.Fields["PT"] != "T" || r.Fields["DU"] != "000345" || r.Fields["P#"] != "7" {
		t.Errorf("record again %+v", r)
	}
}

// TestCheckInAgain checks that a second check-in of the same
// reservation, as after a resync, keeps the charges.
func TestCheckInAgain(t *testing.T) {
	a, _ := newApp(t, Config{Rooms: []string{"101"}})
	a.onEvent(Event{Kind: EventCheckIn, Room: "101", Guest: Guest{Name: "Lee", Reservation: "R1"}})
	now := time.Now()
	a.RecordCall(module.CallRecord{Src: "101", Authenticated: true, Peer: "sip:+15551234567@pstn", Started: now, Answered: now, Ended: now.Add(time.Minute)})
	a.onEvent(Event{Kind: EventCheckIn, Room: "101", Guest: Guest{Name: "Lee Smith", Reservation: "R1"}})
	if r := room(a, "101"); len(r.Charges) != 1 || r.Guest != "Lee Smith" {
		t.Errorf("room %+v", r)
	}
	a.onEvent(Event{Kind: EventCheckIn, Room: "101", Guest: Guest{Name: "Kim", Reservation: "R2"}})
	if r := room(a, "101"); len(r.Charges) != 0 || r.Guest != "Kim" {
		t.Errorf("a new guest: %+v", r)
	}
}

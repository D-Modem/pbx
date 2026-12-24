package hotel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
	"github.com/D-Modem/pbx/service/guard"
)

// The Mitel PMS link: D-PBX acts as a Mitel MiVoice Business system on
// the hotel/motel PMS connection (the "Property Management System"
// chapter of the MiVoice Business Data Interface Specifications). The
// PMS connects to D-PBX over TCP. Each side starts a transmission with
// ENQ, the other side answers ACK, then the message goes as STX, text,
// ETX, and the other side answers ACK or NAK. The text is a function
// code of 3 characters, a status code, and the extension number of the
// room.

// The control bytes of the Mitel link (fias.go has STX and ETX).
const (
	enq = 0x05 // the sender wants to start a transmission
	ack = 0x06 // the last message was accepted
	nak = 0x15 // the last message was not accepted, or the side is busy
)

// mitelPort is the port of the hotel/motel PMS connection of a Mitel
// system.
const mitelPort = "15374"

// Mitel is the "pms" configuration of type "mitel".
type Mitel struct {
	// Listen is the address where the PMS connects; default
	// ":15374", the port of a Mitel system.
	Listen string `json:"listen"`
	// Allow are the networks of the PMS; default the private networks.
	Allow []string `json:"allow"`
	// ExtLen is the length of the extension number in the messages, 5
	// to 7, as the "Hotel Options" of a Mitel system set it; default 5.
	ExtLen int `json:"ext_len"`
	// Units is what a Message Registration message counts: "calls"
	// (1 for each outside call, the default) or "cents" (the price of
	// the call in cents, with "calls": "pbx").
	Units string `json:"units"`
	// Restrictions maps the status code of a Station Restriction
	// message (0 to 5) to a class of service (0 to 3). Default: 0
	// (internal) to 0, 1 (local) to 1, 2 (long distance) to 3.
	Restrictions map[string]string `json:"restrictions"`
}

// mitelLanguages are the language codes of the Language Status message
// as the languages of a guest. The codes 254 and 255 are the local
// languages of a site, so they are not here.
var mitelLanguages = map[int]string{
	0: "EN", 1: "FR", 2: "DE", 3: "ES", 4: "PT", 5: "NL", 6: "IT", 7: "RO",
	8: "PT", 9: "ES", 10: "RU", 11: "SV", 12: "PL", 13: "ZH",
}

// mitelMaid maps the maid statuses of D-PBX (MaidText) to the Maid
// Status codes of Mitel: 6 occupied and clean, 7 occupied and not
// clean, 8 vacant and clean, 9 vacant and not clean.
var mitelMaid = map[int]int{1: 9, 2: 7, 3: 8, 4: 6, 5: 8, 6: 6}

// mitelReservation is the reservation of a guest that the Mitel link
// checks in. The protocol has no reservation numbers, and a room with
// a reservation is occupied: so a second check-in of the same room,
// for example in a general reset, keeps the charges of the stay.
const mitelReservation = "mitel"

// mitelTimes are the timeouts of the link. Tests make them shorter.
type mitelTimes struct {
	answer time.Duration // the wait for ACK or NAK, and for the text after an ACK of an ENQ
	busy   time.Duration // the wait before an ENQ again after a NAK
}

// mitelDriver is the Mitel PMS link as a Driver. It accepts one PMS at
// a time: a new connection takes the place of the old one.
type mitelDriver struct {
	noWake
	cfg    Mitel
	allow  guard.AllowList
	times  mitelTimes
	log    *slog.Logger
	handle func(Event)
	jobs   chan mitelJob
	now    func() time.Time

	mu          sync.Mutex
	conn        net.Conn           // the PMS; nil for none
	addr        net.Addr           // the address of the listener, after Run starts
	initialized bool               // RQINZ went to the PMS after the start of D-PBX
	stop        context.CancelFunc // ends the connection of the PMS; nil for none
}

// mitelJob is one message to the PMS, and the channel of its result.
type mitelJob struct {
	text string
	done chan error
}

// mitelToken is one unit from the PMS: a control byte, or the text of a
// message between STX and ETX.
type mitelToken struct {
	b    byte   // enq, ack or nak; 0 for a message
	text string // the text of a message
}

func init() {
	RegisterDriver("mitel", func(raw json.RawMessage, log *slog.Logger) (Driver, error) {
		var cfg Mitel
		if err := typed.Decode(raw, &cfg); err != nil {
			return nil, err
		}
		return newMitelDriver(cfg, log)
	})
}

// newMitelDriver checks a configuration and makes its driver.
func newMitelDriver(cfg Mitel, log *slog.Logger) (*mitelDriver, error) {
	if cfg.Listen == "" {
		cfg.Listen = ":" + mitelPort
	}
	if cfg.ExtLen == 0 {
		cfg.ExtLen = 5
	}
	if cfg.ExtLen < 5 || cfg.ExtLen > 7 {
		return nil, fmt.Errorf(`"ext_len" %d is not 5, 6 or 7`, cfg.ExtLen)
	}
	switch cfg.Units {
	case "":
		cfg.Units = "calls"
	case "calls", "cents":
	default:
		return nil, fmt.Errorf(`"units" %q is not "calls" or "cents"`, cfg.Units)
	}
	if cfg.Restrictions == nil {
		cfg.Restrictions = map[string]string{"0": COSInternal, "1": COSLocal, "2": COSAll}
	}
	for code, cos := range cfg.Restrictions {
		if len(code) != 1 || code[0] < '0' || code[0] > '5' || !validCOS(cos) {
			return nil, fmt.Errorf(`"restrictions": %q to %q is not a code 0 to 5 to a class of service 0 to 3`, code, cos)
		}
	}
	allow, err := guard.ParseAllow(cfg.Allow)
	if err != nil {
		return nil, err
	}
	return &mitelDriver{cfg: cfg, allow: allow, log: log, now: time.Now,
		times: mitelTimes{answer: 3 * time.Second, busy: 3 * time.Second},
		jobs:  make(chan mitelJob)}, nil
}

// Run accepts the PMS until ctx ends (Driver).
func (d *mitelDriver) Run(ctx context.Context, handle func(Event)) {
	d.handle = handle
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", d.cfg.Listen)
	if err != nil {
		d.log.Error("hotel: no listener for the Mitel PMS", "listen", d.cfg.Listen, "err", err)
		return
	}
	d.mu.Lock()
	d.addr = ln.Addr()
	d.mu.Unlock()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	d.log.Info("hotel: waiting for the Mitel PMS", "listen", ln.Addr().String())
	defer d.replace(nil)
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		ap, _ := netipAddr(c.RemoteAddr())
		if !d.allow.Contains(ap) {
			d.log.Warn("hotel: a PMS connection from a network that is not allowed", "from", c.RemoteAddr().String())
			c.Close()
			continue
		}
		cctx, cancel := context.WithCancel(ctx)
		d.replace(cancel) // one PMS at a time
		go d.serve(cctx, c)
	}
}

// replace ends the connection of the last PMS, and keeps the function
// that ends the next one.
//
//   - stop: ends the new connection; nil for none.
func (d *mitelDriver) replace(stop context.CancelFunc) {
	d.mu.Lock()
	old := d.stop
	d.stop = stop
	d.mu.Unlock()
	if old != nil {
		old()
	}
}

// netipAddr returns the IP address of a TCP address.
func netipAddr(a net.Addr) (netip.Addr, bool) {
	t, ok := a.(*net.TCPAddr)
	if !ok {
		return netip.Addr{}, false
	}
	return t.AddrPort().Addr(), true
}

// Alive tells if a PMS is connected (Driver).
func (d *mitelDriver) Alive() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conn != nil
}

// serve runs the link on one connection until it fails or ctx ends.
func (d *mitelDriver) serve(ctx context.Context, c net.Conn) {
	d.log.Info("hotel: the Mitel PMS connected", "from", c.RemoteAddr().String())
	d.mu.Lock()
	d.conn = c
	first := !d.initialized
	d.initialized = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		if d.conn == c {
			d.conn = nil
		}
		d.mu.Unlock()
		c.Close()
		d.log.Info("hotel: the Mitel PMS disconnected", "from", c.RemoteAddr().String())
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	tokens := make(chan mitelToken, 16)
	go func() {
		readMitel(c, tokens)
		cancel()
	}()
	d.handle(Event{Kind: EventLink})
	if first {
		// After its start, a Mitel system asks the PMS for a general
		// reset, so that the rooms are in sync again.
		go d.send(ctx, "RQINZ     ")
	}
	var expect time.Time // a message text is expected before this time
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-tokens:
			switch {
			case t.b == enq:
				d.write(c, ack)
				expect = d.now().Add(d.times.answer)
			case t.b == 0 && d.now().Before(expect):
				// After a NAK, the PMS can send the text again without an ENQ.
				if d.receive(t.text) {
					d.write(c, ack)
					expect = time.Time{}
				} else {
					d.write(c, nak)
					expect = d.now().Add(d.times.answer)
				}
			}
			// An ACK or NAK out of turn, or a text without an ENQ, is dropped.
		case j := <-d.jobs:
			j.done <- d.transmit(ctx, c, tokens, j.text)
		}
	}
}

// readMitel cuts the bytes from the PMS into tokens until the
// connection fails. A text longer than maxRecord is dropped.
func readMitel(c net.Conn, out chan<- mitelToken) {
	r := bufio.NewReader(c)
	var text []byte
	in := false
	for {
		b, err := r.ReadByte()
		if err != nil {
			return
		}
		switch {
		case b == stx:
			in, text = true, text[:0]
		case b == etx && in:
			in = false
			out <- mitelToken{text: string(text)}
		case in && len(text) < maxRecord:
			text = append(text, b)
		case in:
			in = false
		case b == enq || b == ack || b == nak:
			out <- mitelToken{b: b}
		}
	}
}

// write sends one control byte to the PMS.
func (d *mitelDriver) write(c net.Conn, b byte) {
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	c.Write([]byte{b})
}

// transmit sends one message to the PMS, as a Mitel system does: ENQ
// until the PMS answers ACK (a NAK means busy), then the text, which
// the PMS must ACK. The whole sequence goes again after a NAK or no
// answer to the text, 6 times in all.
func (d *mitelDriver) transmit(ctx context.Context, c net.Conn, tokens <-chan mitelToken, text string) error {
	frame := append(append([]byte{stx}, text...), etx)
	for range 6 {
		if err := d.enquire(ctx, c, tokens); err != nil {
			return err
		}
		c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := c.Write(frame); err != nil {
			return err
		}
		switch got, err := d.await(ctx, tokens); {
		case err != nil:
			return err
		case got == ack:
			return nil
		}
	}
	return fmt.Errorf("%w: no ACK of %q after 6 tries", ErrRefused, strings.TrimSpace(text))
}

// enquire sends ENQ until the PMS answers ACK: 21 times in all when the
// PMS does not answer, and again after each NAK (the PMS is busy).
func (d *mitelDriver) enquire(ctx context.Context, c net.Conn, tokens <-chan mitelToken) error {
	silent := 0
	for {
		d.write(c, enq)
		got, err := d.await(ctx, tokens)
		switch {
		case err != nil:
			return err
		case got == ack:
			return nil
		case got == nak:
			select {
			case <-time.After(d.times.busy):
			case <-ctx.Done():
				return ctx.Err()
			}
		default:
			if silent++; silent >= 21 {
				return errors.New("hotel: the Mitel PMS does not answer")
			}
		}
	}
}

// await returns the next ACK or NAK of the PMS, or 0 after the answer
// time. An ENQ of the PMS (glare) and a text are dropped: the system
// goes first, and the PMS sends its message again later.
func (d *mitelDriver) await(ctx context.Context, tokens <-chan mitelToken) (byte, error) {
	t := time.NewTimer(d.times.answer)
	defer t.Stop()
	for {
		select {
		case tok := <-tokens:
			if tok.b == ack || tok.b == nak {
				return tok.b, nil
			}
		case <-t.C:
			return 0, nil
		case <-ctx.Done():
			return 0, errors.New("hotel: the link to the Mitel PMS is down")
		}
	}
}

// send gives a message to the link and waits for its result.
func (d *mitelDriver) send(ctx context.Context, text string) error {
	if !d.Alive() {
		return errors.New("hotel: the Mitel PMS is not connected")
	}
	j := mitelJob{text: text, done: make(chan error, 1)}
	select {
	case d.jobs <- j:
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Minute):
		return errors.New("hotel: the link to the Mitel PMS is busy")
	}
	select {
	case err := <-j.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ext returns an extension number as the PMS gets it: padded with
// spaces on the right to ExtLen.
func (d *mitelDriver) ext(room string) (string, error) {
	if room == "" || len(room) > d.cfg.ExtLen {
		return "", fmt.Errorf("%w: room %q does not fit in %d digits", ErrRefused, room, d.cfg.ExtLen)
	}
	return fmt.Sprintf("%-*s", d.cfg.ExtLen, room), nil
}

// receive handles the text of one message from the PMS. It returns
// false for a text that it does not know, which gets a NAK.
func (d *mitelDriver) receive(text string) bool {
	if len(text) < 3 {
		return false
	}
	code, rest := text[:3], text[3:]
	room := func(s string) string { return strings.TrimSpace(s) }
	status := func() (byte, string, bool) {
		if len(rest) < 3 {
			return 0, "", false
		}
		return rest[0], room(rest[2:]), room(rest[2:]) != ""
	}
	switch code {
	case "ARE": // ARE YOU THERE
		return text == "AREYUTHERE"
	case "GRS", "END":
		// A general reset: the PMS sends the check-in or check-out of
		// each room. A check-in of an occupied room keeps its stay.
		d.log.Info("hotel: Mitel PMS general reset", "step", code)
		return true
	case "CHK":
		x, rm, ok := status()
		switch {
		case !ok:
			return false
		case x == '1':
			d.handle(Event{Kind: EventCheckIn, Room: rm, Guest: Guest{Reservation: mitelReservation}})
		case x == '0':
			d.handle(Event{Kind: EventCheckOut, Room: rm})
		default:
			return false
		}
	case "MW ":
		x, rm, ok := status()
		if !ok || (x != '0' && x != '1') {
			return false
		}
		d.handle(Event{Kind: EventRoom, Room: rm, Lamp: boolPtr(x == '1')})
	case "DND":
		x, rm, ok := status()
		if !ok || (x != '0' && x != '1') {
			return false
		}
		d.handle(Event{Kind: EventRoom, Room: rm, DND: boolPtr(x == '1')})
	case "RST":
		x, rm, ok := status()
		if !ok || x < '0' || x > '5' {
			return false
		}
		cos, known := d.cfg.Restrictions[string(x)]
		if !known {
			d.log.Info("hotel: a Mitel station restriction with no class of service", "code", string(x), "room", rm)
			return true
		}
		d.handle(Event{Kind: EventRoom, Room: rm, COS: cos})
	case "WKP":
		return d.wake(rest)
	case "NAM":
		return d.name(rest)
	case "LNG":
		if len(rest) < 4 {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(rest[:3]))
		rm := room(rest[3:])
		if err != nil || rm == "" {
			return false
		}
		if lang, ok := mitelLanguages[n]; ok {
			d.handle(Event{Kind: EventChange, Room: rm, Guest: Guest{Language: lang}})
		}
	case "DPT", "LOC", "VIP", "LMT", "STE":
		// The department, the location, VIP, the credit limit and the
		// suites have no place in D-PBX: accepted, and dropped.
		return len(rest) > 0
	default:
		return false
	}
	return true
}

// wake handles a Wake-Up message: the time hhmm in 24 hours, then the
// room. Four spaces clear the wake-up calls of the room. The call is
// at the next such time.
func (d *mitelDriver) wake(rest string) bool {
	if len(rest) < 5 {
		return false
	}
	hhmm, rm := rest[:4], strings.TrimSpace(rest[4:])
	if rm == "" {
		return false
	}
	if strings.TrimSpace(hhmm) == "" {
		d.handle(Event{Kind: EventWakeClear, Room: rm})
		return true
	}
	h, err1 := strconv.Atoi(hhmm[:2])
	m, err2 := strconv.Atoi(hhmm[2:])
	if err1 != nil || err2 != nil || h > 23 || m > 59 {
		return false
	}
	now := d.now()
	at := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	d.handle(Event{Kind: EventWakeSet, Room: rm, Wake: at})
	return true
}

// name handles a Name message: the operation (1 add, 2 replace, 3
// delete, 4 transfer), a space, the name in 21 characters, then the
// room. A transfer gives the room it comes from and the room it goes
// to. D-PBX keeps one name for each room.
func (d *mitelDriver) name(rest string) bool {
	if len(rest) < 2+21+1 {
		return false
	}
	op, name, rooms := rest[0], guestName(rest[2:23]), strings.Fields(rest[23:])
	switch {
	case (op == '1' || op == '2') && len(rooms) == 1:
		d.handle(Event{Kind: EventChange, Room: rooms[0], Guest: Guest{Name: name}})
	case op == '3' && len(rooms) == 1:
		// D-PBX keeps the name until the check-out.
	case op == '4' && len(rooms) == 2:
		d.handle(Event{Kind: EventChange, Room: rooms[1], Guest: Guest{Name: name}})
	default:
		return false
	}
	return true
}

// guestName turns the NAME field of Mitel, "LASTNAME,FIRSTNAME" or
// "LASTNAME", into the name as people write it: "Firstname Lastname".
func guestName(field string) string {
	last, first, ok := strings.Cut(strings.TrimSpace(field), ",")
	if !ok {
		return last
	}
	return strings.TrimSpace(strings.TrimSpace(first) + " " + strings.TrimSpace(last))
}

// Post sends a charge as a Message Registration message (Driver): the
// count of 1 for a call, or its price in cents with "units": "cents".
// The protocol has no minibar charges, so the PMS refuses them.
func (d *mitelDriver) Post(ctx context.Context, p Posting) error {
	if p.Kind == ChargeMinibar {
		return fmt.Errorf("%w: the Mitel protocol has no minibar charges", ErrRefused)
	}
	units := int64(1)
	if d.cfg.Units == "cents" {
		units = (p.Amount + 5) / 10
	}
	if units < 0 || units > 9999 {
		return fmt.Errorf("%w: %d units do not fit in 4 digits", ErrRefused, units)
	}
	ext, err := d.ext(p.Room)
	if err != nil {
		return err
	}
	return d.send(ctx, fmt.Sprintf("MR %04d%s", units, ext))
}

// Maid sends a Maid Status message (Driver). The maid ID form of the
// message needs support in the PMS, so the driver sends the short form.
func (d *mitelDriver) Maid(ctx context.Context, room string, status int, _ string) error {
	code, ok := mitelMaid[status]
	if !ok {
		return nil
	}
	ext, err := d.ext(room)
	if err != nil {
		return err
	}
	return d.send(ctx, fmt.Sprintf("STS%d %s", code, ext))
}

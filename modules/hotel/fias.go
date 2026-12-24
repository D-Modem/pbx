package hotel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

// The link control bytes of FIAS.
const (
	stx = 0x02 // the start of a record
	etx = 0x03 // the end of a record
)

// maxRecord is the longest record that the link reads. FIAS records
// are at most 2000 characters.
const maxRecord = 8192

// record is one FIAS record: a record ID such as "GI", and its fields
// by field ID, such as "RN" for the room number.
type record struct {
	ID     string
	Fields map[string]string
	order  []string // the field IDs in the order of encode
}

// newRecord makes a record from pairs of field ID and value, in the
// order of the pairs.
func newRecord(id string, pairs ...string) record {
	r := record{ID: id, Fields: map[string]string{}}
	for i := 0; i+1 < len(pairs); i += 2 {
		r.set(pairs[i], pairs[i+1])
	}
	return r
}

// set adds or changes a field.
func (r *record) set(field, value string) {
	if _, ok := r.Fields[field]; !ok {
		r.order = append(r.order, field)
	}
	r.Fields[field] = value
}

// has tells if the record has a field, also an empty one such as the
// swap flag SF.
func (r record) has(field string) bool {
	_, ok := r.Fields[field]
	return ok
}

// encode returns the framed record: STX, "ID|F1value|F2value|", ETX.
// A value cannot have "|" or a control byte; encode removes them.
func (r record) encode() []byte {
	var b strings.Builder
	b.WriteByte(stx)
	b.WriteString(r.ID)
	b.WriteByte('|')
	for _, f := range r.order {
		b.WriteString(f)
		b.WriteString(clean(r.Fields[f]))
		b.WriteByte('|')
	}
	b.WriteByte(etx)
	return []byte(b.String())
}

// clean removes the field separator and the control bytes from a value.
func clean(v string) string {
	return strings.Map(func(c rune) rune {
		if c == '|' || c < 0x20 || c == 0x7f {
			return -1
		}
		return c
	}, v)
}

// parseRecord reads the data of one record, with no STX and ETX. The
// first part is the record ID; each other part is a field ID of 2
// characters and its value.
func parseRecord(data string) (record, bool) {
	parts := strings.Split(strings.TrimSuffix(data, "|"), "|")
	if len(parts[0]) != 2 {
		return record{}, false
	}
	r := newRecord(parts[0])
	for _, p := range parts[1:] {
		if len(p) >= 2 {
			r.set(p[:2], p[2:])
		}
	}
	return r, true
}

// readRecords reads the framed records of a stream and gives each to
// fn. It skips the bytes outside of a frame, such as ACK, NAK or an
// LRC. It returns the error of the stream.
func readRecords(r io.Reader, fn func(record)) error {
	br := bufio.NewReader(r)
	for {
		if _, err := br.ReadSlice(stx); err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
		data, err := br.ReadString(etx)
		if err != nil {
			return err
		}
		data = data[:len(data)-1]
		if i := strings.LastIndexByte(data, stx); i >= 0 {
			data = data[i+1:] // a frame with no end: keep the last start
		}
		if len(data) > maxRecord {
			continue
		}
		if rec, ok := parseRecord(data); ok {
			fn(rec)
		}
	}
}

// fiasDate and fiasTime are the layouts of the fields DA and TI.
const (
	fiasDate = "060102"
	fiasTime = "150405"
)

// stamp returns the DA and TI fields of a time.
func stamp(t time.Time) (date, clock string) { return t.Format(fiasDate), t.Format(fiasTime) }

// parseStamp reads the DA and TI fields of a record in a location. An
// empty or bad field gives false.
func parseStamp(r record, loc *time.Location) (time.Time, bool) {
	t, err := time.ParseInLocation(fiasDate+fiasTime, r.Fields["DA"]+r.Fields["TI"], loc)
	return t, err == nil
}

// FIAS is the configuration of the link to the hotel software (the
// PMS), for example Oracle OPERA through its IFC8 interface. D-PBX is
// the TCP client, and the interface is the server.
type FIAS struct {
	// Addr is the host and port of the interface, for example
	// "10.0.0.5:5010".
	Addr string `json:"addr"`
	// Resync asks the PMS for all rooms after each link start
	// (database resync). Use it only when the rooms are not in sync:
	// it is a large load on the PMS.
	Resync bool `json:"resync"`
	// Charges is the old form of the app setting "calls": "pms". It
	// is kept for old configurations.
	Charges bool `json:"charges"`
}

// linkRecords are the records that D-PBX asks for and sends, with their
// fields, for the LR records at link start.
var linkRecords = [][2]string{
	{"GI", "RNG#GNGLGSCSSF"},
	{"GO", "RNG#GSSF"},
	{"GC", "RNG#GNGLGSCSRO"},
	{"RE", "RNCSDNMLRS"},
	{"WR", "RNDATI"},
	{"WC", "RNDATI"},
	{"WA", "RNASDATI"},
	{"PS", "RNPTTADDDUMAM#P#DATI"},
	{"PA", "RNASP#DATI"},
}

// liveCheck is the time between two LS records that check the link.
// The interface wants at most one in 5 minutes.
const liveCheck = 5 * time.Minute

// postWait is the longest wait for the answer (PA) to a posting.
const postWait = 30 * time.Second

// link is the connection to the FIAS interface. It connects again
// after an error.
type link struct {
	cfg     FIAS
	version string           // the version of D-PBX for the LD record
	handle  func(r record)   // gets each data record from the PMS
	up      func()           // called when the link becomes active; nil for none
	now     func() time.Time // time.Now; tests change it
	dial    func(ctx context.Context) (net.Conn, error)
	log     *slog.Logger

	mu     sync.Mutex
	conn   net.Conn
	alive  bool        // the PMS sent LA after our LD/LR/LA
	answer chan record // the PA records, for the posting that waits
}

// newLink makes a link. run starts it.
func newLink(cfg FIAS, version string, handle func(record), log *slog.Logger) *link {
	l := &link{cfg: cfg, version: version, handle: handle, now: time.Now, log: log,
		answer: make(chan record, 1)}
	l.dial = func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", cfg.Addr)
	}
	return l
}

// Alive tells if the link to the PMS is up.
func (l *link) Alive() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.alive
}

// send writes one record. It returns an error if the link is not
// connected.
func (l *link) send(r record) error {
	l.mu.Lock()
	c := l.conn
	l.mu.Unlock()
	if c == nil {
		return errors.New("hotel: the link to the PMS is down")
	}
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.Write(r.encode())
	return err
}

// stamped returns a record with DA and TI of now after the pairs.
func (l *link) stamped(id string, pairs ...string) record {
	da, ti := stamp(l.now())
	return newRecord(id, append(pairs, "DA", da, "TI", ti)...)
}

// run connects, and connects again after an error, until ctx ends.
func (l *link) run(ctx context.Context) {
	for wait := time.Second; ctx.Err() == nil; wait = min(2*wait, time.Minute) {
		c, err := l.dial(ctx)
		if err == nil {
			l.log.Info("hotel: connected to the PMS", "addr", l.cfg.Addr)
			start := time.Now()
			err = l.serve(ctx, c)
			if time.Since(start) > time.Minute {
				wait = time.Second
			}
		}
		if ctx.Err() != nil {
			return
		}
		l.log.Warn("hotel: the link to the PMS is down", "addr", l.cfg.Addr, "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

// serve exchanges records on one connection until it fails or ctx
// ends. It sends LE when ctx ends.
func (l *link) serve(ctx context.Context, c net.Conn) error {
	l.mu.Lock()
	l.conn, l.alive = c, false
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.conn, l.alive = nil, false
		l.mu.Unlock()
		c.Close()
	}()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	got := make(chan struct{}, 1) // a record came: the link is not idle
	done := make(chan error, 1)
	go func() {
		done <- readRecords(c, func(r record) {
			select {
			case got <- struct{}{}:
			default:
			}
			l.receive(r)
		})
		cancel()
	}()
	// The interface usually starts with LS. With no record in 3
	// seconds, D-PBX starts the link.
	select {
	case <-got:
	case <-time.After(3 * time.Second):
		l.send(l.stamped("LS"))
	case <-cctx.Done():
	}
	check := time.NewTicker(liveCheck)
	defer check.Stop()
	idle := 0
	for {
		select {
		case <-cctx.Done():
			if ctx.Err() != nil {
				l.send(l.stamped("LE"))
				return ctx.Err()
			}
			return <-done
		case <-got:
			idle = 0
		case <-check.C:
			if idle++; idle > 2 {
				return errors.New("hotel: no record from the PMS in 10 minutes")
			}
			l.send(l.stamped("LS"))
		}
	}
}

// receive handles one record from the PMS: the link records here, the
// data records in handle.
func (l *link) receive(r record) {
	switch r.ID {
	case "LS":
		l.start()
	case "LA":
		l.mu.Lock()
		was := l.alive
		l.alive = true
		l.mu.Unlock()
		if !was {
			l.log.Info("hotel: the link to the PMS is active")
			if l.up != nil {
				l.up()
			}
			if l.cfg.Resync {
				l.send(l.stamped("DR"))
			}
		}
	case "LE":
		l.mu.Lock()
		l.alive = false
		l.mu.Unlock()
		l.log.Info("hotel: the PMS ended the link")
	case "PA":
		select {
		case l.answer <- r:
		default:
		}
	case "LD", "LR", "LC", "DS", "DE":
		// Nothing to do.
	default:
		l.handle(r)
	}
}

// start sends the link description, the link records and LA, as the
// answer to LS.
func (l *link) start() {
	l.mu.Lock()
	l.alive = false
	l.mu.Unlock()
	l.send(l.stamped("LD", "V#", l.version, "IF", "PB"))
	for _, lr := range linkRecords {
		l.send(newRecord("LR", "RI", lr[0], "FL", lr[1]))
	}
	l.send(l.stamped("LA"))
}

// post sends one posting and waits for its answer. It returns the
// answer status, for example "OK", or an error if the link is down or
// the PMS did not answer.
func (l *link) post(ctx context.Context, p record) (string, error) {
	if !l.Alive() {
		return "", errors.New("hotel: the link to the PMS is not active")
	}
	// Drop an old answer that came too late.
	select {
	case <-l.answer:
	default:
	}
	if err := l.send(p); err != nil {
		return "", err
	}
	t := time.NewTimer(postWait)
	defer t.Stop()
	for {
		select {
		case a := <-l.answer:
			if a.Fields["P#"] != p.Fields["P#"] {
				continue
			}
			return a.Fields["AS"], nil
		case <-t.C:
			return "", errors.New("hotel: no answer from the PMS to the posting")
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// fiasDriver is the FIAS link as a Driver.
type fiasDriver struct {
	link   *link
	handle func(Event) // set by Run before the link starts
}

func init() {
	RegisterDriver("fias", func(raw json.RawMessage, log *slog.Logger) (Driver, error) {
		var cfg FIAS
		if err := typed.Decode(raw, &cfg); err != nil {
			return nil, err
		}
		return newFIASDriver(cfg, log)
	})
}

// newFIASDriver makes the FIAS driver of a configuration.
func newFIASDriver(cfg FIAS, log *slog.Logger) (*fiasDriver, error) {
	if cfg.Addr == "" {
		return nil, errors.New(`"addr" is not set`)
	}
	d := &fiasDriver{}
	d.link = newLink(cfg, "1.0", d.receive, log)
	return d, nil
}

// Run keeps the link until ctx ends (Driver).
func (d *fiasDriver) Run(ctx context.Context, handle func(Event)) {
	d.handle = handle
	d.link.up = func() { handle(Event{Kind: EventLink}) }
	d.link.run(ctx)
}

// Alive tells if the PMS answered the link start (Driver).
func (d *fiasDriver) Alive() bool { return d.link.Alive() }

// receive turns a data record from the PMS into an event.
func (d *fiasDriver) receive(r record) {
	room := r.Fields["RN"]
	if room == "" {
		return
	}
	f := r.Fields
	guest := Guest{Name: f["GN"], Reservation: f["G#"], Language: f["GL"], COS: f["CS"]}
	switch r.ID {
	case "GI":
		d.handle(Event{Kind: EventCheckIn, Room: room, Guest: guest})
	case "GO":
		d.handle(Event{Kind: EventCheckOut, Room: room})
	case "GC":
		d.handle(Event{Kind: EventChange, Room: room, From: f["RO"], Guest: guest})
	case "RE":
		e := Event{Kind: EventRoom, Room: room, COS: f["CS"]}
		if r.has("DN") {
			e.DND = boolPtr(f["DN"] == "Y")
		}
		if r.has("ML") {
			e.Lamp = boolPtr(f["ML"] == "Y")
		}
		d.handle(e)
	case "WR", "WC":
		at, ok := parseStamp(r, time.Local)
		if r.ID == "WR" && !ok {
			return
		}
		kind := map[string]string{"WR": EventWakeSet, "WC": EventWakeClear}[r.ID]
		d.handle(Event{Kind: kind, Room: room, Wake: at})
	}
}

// Post sends a PS record and waits for its PA (Driver). A call with an
// amount is a direct charge (PT C) with the total in cents (TA); a call
// with no amount gives the number and the duration (PT T), and the PMS
// sets the price.
func (d *fiasDriver) Post(ctx context.Context, p Posting) error {
	status, err := d.link.post(ctx, postingRecord(p))
	if err != nil {
		return err
	}
	if status != "OK" {
		return fmt.Errorf("%w: answer %q to P# %d", ErrRefused, status, p.Seq)
	}
	return nil
}

// postingRecord returns the PS record of a posting.
func postingRecord(p Posting) record {
	pairs := []string{"RN", p.Room}
	switch p.Kind {
	case ChargeMinibar:
		pairs = append(pairs, "PT", "M", "MA", p.Article, "M#", strconv.Itoa(p.Count))
	default:
		secs := int(p.Talk.Round(time.Second) / time.Second)
		du := fmt.Sprintf("%02d%02d%02d", secs/3600, secs/60%60, secs%60)
		if p.Amount > 0 {
			pairs = append(pairs, "PT", "C", "TA", strconv.FormatInt((p.Amount+5)/10, 10), "DD", p.Number, "DU", du)
		} else {
			pairs = append(pairs, "PT", "T", "DD", p.Number, "DU", du)
		}
	}
	da, ti := stamp(p.Time)
	return newRecord("PS", append(pairs, "DA", da, "TI", ti, "P#", strconv.Itoa(p.Seq))...)
}

// fieldsPosting reads a posting that an older version kept as the
// fields of its PS record.
func fieldsPosting(f map[string]string, room string, at time.Time) Posting {
	seq, _ := strconv.Atoi(f["P#"])
	p := Posting{Seq: seq, Room: room, Time: at, Kind: ChargeCall, Number: f["DD"], Text: f["DD"]}
	if f["PT"] == "M" {
		p.Kind, p.Article, p.Text = ChargeMinibar, f["MA"], f["MA"]
		p.Count, _ = strconv.Atoi(f["M#"])
	}
	if du := f["DU"]; len(du) == 6 {
		h, _ := strconv.Atoi(du[:2])
		m, _ := strconv.Atoi(du[2:4])
		s, _ := strconv.Atoi(du[4:])
		p.Talk = time.Duration(h*3600+m*60+s) * time.Second
	}
	return p
}

// Maid sends an RE record with the room status (Driver).
func (d *fiasDriver) Maid(_ context.Context, room string, status int, by string) error {
	re := newRecord("RE", "RN", room, "RS", strconv.Itoa(status))
	if by != "" {
		re.set("ID", by)
	}
	return d.link.send(re)
}

// WakeResult sends a WA record (Driver).
func (d *fiasDriver) WakeResult(_ context.Context, room string, at time.Time, answered bool) error {
	status := "OK"
	if !answered {
		status = "NR"
	}
	da, ti := stamp(at)
	return d.link.send(newRecord("WA", "RN", room, "DA", da, "TI", ti, "AS", status))
}

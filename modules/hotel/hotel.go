// Package hotel is app.hotel: the phones of hotel rooms. A guest
// checks in and out from the web GUI, the control API or the hotel
// software (the PMS) through FIAS. Each room has a class of service
// that selects the context of its calls, a maid status that the
// housekeeping staff sets from the room phone, and minibar charges.
// The PMS gets the maid status, the charges of the calls and the
// minibar, and the results of the wake-up calls.
package hotel

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/jsonfile"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/wakeup"
)

// info is the registry entry of app.hotel. init sets it.
var info module.Info

func init() {
	info = module.Info{ID: "app.hotel", New: func() module.Module { return new(App) }}
	module.Register(info)
}

// The classes of service of FIAS (the field CS).
const (
	COSInternal = "0" // calls in the hotel only
	COSLocal    = "1" // local calls
	COSNational = "2" // national calls
	COSAll      = "3" // no restrictions
)

// The maid statuses of FIAS (the field RS).
var maidStatus = map[int]string{
	1: "Dirty, vacant", 2: "Dirty, occupied", 3: "Clean, vacant",
	4: "Clean, occupied", 5: "Inspected, vacant", 6: "Inspected, occupied",
}

// MaidText returns the name of a maid status, for example "Clean,
// vacant"; "" for 0 (not known).
func MaidText(status int) string { return maidStatus[status] }

// Config is the configuration of app.hotel.
type Config struct {
	// File keeps the rooms; default /var/spool/dpbx/hotel.json.
	File string `json:"file"`
	// Rooms are the numbers of the room phones. A room that the PMS
	// checks in is added.
	Rooms []string `json:"rooms"`
	// Contexts maps a class of service ("0" to "3") to the context of
	// the calls of the room. A class with no context keeps the context
	// of the extension.
	Contexts map[string]string `json:"contexts"`
	// Vacant is the class of service of a room with no guest; default
	// "0" (calls in the hotel only).
	Vacant string `json:"vacant"`
	// Guest is the class of service at check-in when the check-in does
	// not give one; default "3".
	Guest string `json:"guest"`
	// Currency is the currency of the minibar prices; default "USD".
	Currency string `json:"currency"`
	// Minibar maps an article number to its item.
	Minibar map[string]Item `json:"minibar"`
	// FIAS is the link to the hotel software; nil for none.
	FIAS *FIAS `json:"fias"`
}

// Item is one article of the minibar.
type Item struct {
	Name  string  `json:"name"`
	Price float64 `json:"price"` // the price of one; 0 if the PMS has the price
}

// Room is the state of one room.
type Room struct {
	Number      string    `json:"number"`
	Guest       string    `json:"guest,omitempty"`       // the name of the guest; empty for a vacant room
	Reservation string    `json:"reservation,omitempty"` // the reservation number of the PMS (G#)
	Language    string    `json:"language,omitempty"`    // the language of the guest, for example "EN"
	Since       time.Time `json:"since,omitzero"`        // the check-in
	COS         string    `json:"cos"`                   // the class of service, "0" to "3"
	Maid        int       `json:"maid,omitempty"`        // the maid status, 1 to 6; 0 if not known
	DND         bool      `json:"dnd,omitempty"`         // do not disturb, from the PMS
	Message     bool      `json:"message,omitempty"`     // the PMS has a message for the guest
	Charges     []Charge  `json:"charges,omitempty"`     // the charges since the check-in
}

// Occupied tells if a guest is in the room.
func (r Room) Occupied() bool { return r.Guest != "" || r.Reservation != "" }

// The kinds of a charge.
const (
	ChargeCall    = "call"
	ChargeMinibar = "minibar"
)

// Charge is one charge of a room: a call or a minibar article.
type Charge struct {
	Time   time.Time     `json:"time"`
	Kind   string        `json:"kind"`             // ChargeCall or ChargeMinibar
	Text   string        `json:"text"`             // the number, or the name of the article
	Talk   time.Duration `json:"talk,omitempty"`   // the talk time of a call
	Count  int           `json:"count,omitempty"`  // the number of articles
	Amount int64         `json:"amount,omitempty"` // in 1/1000 of the currency; 0 if the PMS sets the price
	Posted bool          `json:"posted,omitempty"` // the PMS accepted the posting
}

// Guest is a check-in.
type Guest struct {
	Name        string `json:"name"`
	Reservation string `json:"reservation"`
	Language    string `json:"language"`
	COS         string `json:"cos"` // empty: Config.Guest
}

// ErrNoRoom is the error for a room that the hotel does not have.
var ErrNoRoom = errors.New("app.hotel: no such room")

// state is what the file keeps.
type state struct {
	Rooms    map[string]*Room `json:"rooms"`
	Postings []posting        `json:"postings,omitempty"` // the postings that wait for the PMS
	Seq      int              `json:"seq"`                // the last posting number (P#)
}

// posting is a charge that waits for the PMS.
type posting struct {
	Room   string            `json:"room"`
	Charge time.Time         `json:"charge"` // the time of the charge in Room.Charges
	Fields map[string]string `json:"fields"`
	Order  []string          `json:"order"`
}

// Waker is the wake-up calls of app.wakeup.
type Waker interface {
	Add(c wakeup.Call) (string, error)
	Remove(id string) bool
	Calls() []wakeup.Call
	SetResultHook(f func(wakeup.Result))
}

// App is app.hotel.
type App struct {
	cfg      Config
	features module.Features // do not disturb and the forwards; nil for none
	speaker  module.Speaker  // nil: beeps in place of the texts
	events   module.EventSink
	log      *slog.Logger
	now      func() time.Time
	link     *link // nil with no FIAS
	stop     context.CancelFunc
	done     sync.WaitGroup

	mu    sync.Mutex
	st    state
	waker Waker
	wakes map[string]time.Time // wake-up call ID to its time, for the answer to the PMS
}

// ModuleInfo returns the registry entry of the module.
func (a *App) ModuleInfo() module.Info { return info }

// Provision reads the configuration and the rooms, and starts the link
// to the PMS.
func (a *App) Provision(host module.Host) error {
	a.log = host.Logger()
	if err := host.Decode(&a.cfg); err != nil {
		return fmt.Errorf("app.hotel: %w", err)
	}
	if err := a.cfg.defaults(); err != nil {
		return err
	}
	a.features, _ = host.(module.Features)
	a.speaker, _ = host.(module.Speaker)
	a.events, _ = host.(module.EventSink)
	if a.now == nil {
		a.now = time.Now
	}
	a.wakes = map[string]time.Time{}
	if err := jsonfile.Read(a.cfg.File, &a.st); err != nil {
		return fmt.Errorf("app.hotel: %w", err)
	}
	if a.st.Rooms == nil {
		a.st.Rooms = map[string]*Room{}
	}
	for _, n := range a.cfg.Rooms {
		if a.st.Rooms[n] == nil {
			a.st.Rooms[n] = &Room{Number: n, COS: a.cfg.Vacant}
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	a.stop = stop
	if a.cfg.FIAS != nil {
		a.link = newLink(*a.cfg.FIAS, "1.0", a.fromPMS, a.log)
		a.done.Add(2)
		go func() { defer a.done.Done(); a.link.run(ctx) }()
		go func() { defer a.done.Done(); a.poster(ctx) }()
	}
	return nil
}

// defaults checks the configuration and sets the defaults.
func (c *Config) defaults() error {
	if c.File == "" {
		c.File = "/var/spool/dpbx/hotel.json"
	}
	if c.Vacant == "" {
		c.Vacant = COSInternal
	}
	if c.Guest == "" {
		c.Guest = COSAll
	}
	if c.Currency == "" {
		c.Currency = "USD"
	}
	for _, cos := range append(slices.Collect(maps.Keys(c.Contexts)), c.Vacant, c.Guest) {
		if !validCOS(cos) {
			return fmt.Errorf("app.hotel: class of service %q is not 0, 1, 2 or 3", cos)
		}
	}
	if c.FIAS != nil && c.FIAS.Addr == "" {
		return errors.New(`app.hotel: "fias" needs "addr"`)
	}
	return nil
}

// validCOS tells if a class of service is "0" to "3".
func validCOS(cos string) bool { return len(cos) == 1 && cos[0] >= '0' && cos[0] <= '3' }

// Close stops the link to the PMS.
func (a *App) Close() error {
	if a.stop != nil {
		a.stop()
	}
	a.done.Wait()
	return nil
}

// SetWaker connects the wake-up calls of app.wakeup: the PMS can set
// and clear them, and gets their results. A check-out cancels them.
func (a *App) SetWaker(w Waker) {
	a.mu.Lock()
	a.waker = w
	a.mu.Unlock()
	w.SetResultHook(a.wakeResult)
}

// HasWaker tells if SetWaker connected the wake-up calls.
func (a *App) HasWaker() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.waker != nil
}

// Currency returns the currency of the charges.
func (a *App) Currency() string { return a.cfg.Currency }

// Linked tells if the link to the PMS is active; false with no FIAS.
func (a *App) Linked() bool { return a.link != nil && a.link.Alive() }

// Rooms returns a copy of the rooms, in the order of their numbers.
func (a *App) Rooms() []Room {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Room, 0, len(a.st.Rooms))
	for _, r := range a.st.Rooms {
		c := *r
		c.Charges = slices.Clone(r.Charges)
		out = append(out, c)
	}
	slices.SortFunc(out, func(x, y Room) int { return compareRooms(x.Number, y.Number) })
	return out
}

// compareRooms sorts room numbers as numbers when both are numbers.
func compareRooms(x, y string) int {
	nx, ex := strconv.Atoi(x)
	ny, ey := strconv.Atoi(y)
	if ex == nil && ey == nil {
		return cmp.Compare(nx, ny)
	}
	return cmp.Compare(x, y)
}

// UserContext returns the context of the class of service of a room
// (core.Restrictor). A user that is not a room keeps its context.
func (a *App) UserContext(user string) (string, bool) {
	a.mu.Lock()
	r := a.st.Rooms[user]
	cos := ""
	if r != nil {
		cos = r.COS
	}
	a.mu.Unlock()
	name, ok := a.cfg.Contexts[cos]
	return name, ok && r != nil
}

// change runs f on a room under the lock, saves the file, and sends an
// event. It returns ErrNoRoom if the room does not exist and add is
// false.
func (a *App) change(number string, add bool, f func(r *Room)) error {
	a.mu.Lock()
	r := a.st.Rooms[number]
	if r == nil {
		if !add {
			a.mu.Unlock()
			return ErrNoRoom
		}
		r = &Room{Number: number, COS: a.cfg.Vacant}
		a.st.Rooms[number] = r
	}
	f(r)
	snap := *r
	snap.Charges = nil
	err := jsonfile.Write(a.cfg.File, a.st)
	a.mu.Unlock()
	if err != nil {
		a.log.Error("app.hotel: the rooms are not saved", "file", a.cfg.File, "err", err)
	}
	if a.events != nil {
		a.events.Event("hotel.room", snap)
	}
	return nil
}

// CheckIn puts a guest in a room. The room gets the class of service of
// the guest, and its charges start again.
//
//   - add: add the room if it does not exist (a check-in from the PMS).
func (a *App) CheckIn(ctx context.Context, number string, g Guest, add bool) error {
	if g.COS == "" {
		g.COS = a.cfg.Guest
	}
	if !validCOS(g.COS) {
		return fmt.Errorf("app.hotel: class of service %q is not 0, 1, 2 or 3", g.COS)
	}
	err := a.change(number, add, func(r *Room) {
		r.Guest, r.Reservation, r.Language, r.COS = g.Name, g.Reservation, g.Language, g.COS
		r.Since, r.Charges, r.Message = a.now(), nil, false
	})
	if err == nil {
		a.log.Info("app.hotel: check-in", "room", number, "reservation", g.Reservation)
		a.resetPhone(ctx, number)
	}
	return err
}

// CheckOut makes a room vacant: the class of service goes back to
// Config.Vacant, and do not disturb, the forwards and the wake-up calls
// of the room are cleared. It returns the charges of the stay.
func (a *App) CheckOut(ctx context.Context, number string) ([]Charge, error) {
	var charges []Charge
	err := a.change(number, false, func(r *Room) {
		charges = r.Charges
		*r = Room{Number: r.Number, COS: a.cfg.Vacant, Maid: r.Maid}
	})
	if err != nil {
		return nil, err
	}
	a.log.Info("app.hotel: check-out", "room", number, "charges", len(charges))
	a.resetPhone(ctx, number)
	a.mu.Lock()
	w := a.waker
	a.mu.Unlock()
	if w != nil {
		for _, c := range w.Calls() {
			if c.User == number {
				w.Remove(c.ID)
			}
		}
	}
	return charges, nil
}

// resetPhone clears do not disturb and the forwards of a room phone,
// so that the next guest does not get the settings of the last guest.
func (a *App) resetPhone(ctx context.Context, number string) {
	if a.features == nil {
		return
	}
	if err := a.features.SetUserFeatures(ctx, number, module.UserFeatures{}); err != nil {
		a.log.Warn("app.hotel: the phone settings are not cleared", "room", number, "err", err)
	}
}

// Move moves the guest of a room to another room, with the charges.
func (a *App) Move(ctx context.Context, from, to string) error {
	var g Room
	a.mu.Lock()
	r := a.st.Rooms[from]
	if r != nil {
		g = *r
	}
	a.mu.Unlock()
	if r == nil {
		return ErrNoRoom
	}
	if err := a.change(to, true, func(n *Room) {
		n.Guest, n.Reservation, n.Language, n.COS, n.Since, n.Charges = g.Guest, g.Reservation, g.Language, g.COS, g.Since, g.Charges
	}); err != nil {
		return err
	}
	_, err := a.CheckOut(ctx, from)
	return err
}

// SetCOS changes the class of service of a room.
func (a *App) SetCOS(number, cos string) error {
	if !validCOS(cos) {
		return fmt.Errorf("app.hotel: class of service %q is not 0, 1, 2 or 3", cos)
	}
	return a.change(number, false, func(r *Room) { r.COS = cos })
}

// SetMaid sets the maid status of a room and sends it to the PMS.
//
//   - status: 1 to 6 (see MaidText).
//   - by: the user that set it, for the PMS; empty for none.
func (a *App) SetMaid(number string, status int, by string) error {
	if maidStatus[status] == "" {
		return fmt.Errorf("app.hotel: maid status %d is not 1 to 6", status)
	}
	if err := a.change(number, false, func(r *Room) { r.Maid = status }); err != nil {
		return err
	}
	if a.link != nil {
		re := newRecord("RE", "RN", number, "RS", strconv.Itoa(status))
		if by != "" {
			re.set("ID", by)
		}
		if err := a.link.send(re); err != nil {
			a.log.Warn("app.hotel: the maid status did not go to the PMS", "room", number, "err", err)
		}
	}
	return nil
}

// AddMinibar adds a minibar charge to a room and posts it to the PMS.
//
//   - article: the article number of Config.Minibar.
//   - count: the number of articles, 1 or more.
func (a *App) AddMinibar(number, article string, count int) error {
	item, ok := a.cfg.Minibar[article]
	if !ok {
		return fmt.Errorf("app.hotel: no minibar article %q", article)
	}
	if count < 1 {
		return errors.New("app.hotel: the count must be 1 or more")
	}
	c := Charge{Time: a.now(), Kind: ChargeMinibar, Text: cmp.Or(item.Name, article), Count: count,
		Amount: int64(item.Price*1000+0.5) * int64(count)}
	return a.charge(number, c, "PT", "M", "MA", article, "M#", strconv.Itoa(count))
}

// charge adds a charge to an occupied room and, with a link to the PMS,
// queues its posting.
//
//   - pairs: the fields of the posting after RN and before DA, TI and
//     P#.
func (a *App) charge(number string, c Charge, pairs ...string) error {
	post := a.link != nil
	var occupied bool
	err := a.change(number, false, func(r *Room) {
		if occupied = r.Occupied(); !occupied {
			return
		}
		r.Charges = append(r.Charges, c)
		if !post {
			return
		}
		a.st.Seq = a.st.Seq%9999 + 1
		da, ti := stamp(c.Time)
		p := newRecord("PS", append(append([]string{"RN", number}, pairs...), "DA", da, "TI", ti, "P#", strconv.Itoa(a.st.Seq))...)
		a.st.Postings = append(a.st.Postings, posting{Room: number, Charge: c.Time, Fields: p.Fields, Order: p.order})
	})
	if err == nil && !occupied {
		return fmt.Errorf("app.hotel: room %s has no guest", number)
	}
	if err == nil && post {
		a.link.notify()
	}
	return err
}

// RecordCall adds the charge of an answered outside call from an
// occupied room (module.CallRecorder). With "charges" in the FIAS
// configuration, the PMS gets the number and the duration, and sets
// the price.
func (a *App) RecordCall(rec module.CallRecord) {
	if !rec.Authenticated || rec.Trunk != "" || rec.Answered.IsZero() {
		return
	}
	_, rest, _ := strings.Cut(rec.Peer, ":")
	number, trunk, out := strings.Cut(rest, "@")
	if !out || trunk == "" || number == "" {
		return // a call in the hotel
	}
	a.mu.Lock()
	r := a.st.Rooms[rec.Src]
	occupied := r != nil && r.Occupied()
	a.mu.Unlock()
	if !occupied {
		return
	}
	talk := rec.Billable()
	c := Charge{Time: rec.Started, Kind: ChargeCall, Text: number, Talk: talk}
	digits := strings.TrimPrefix(number, "+")
	if a.cfg.FIAS == nil || !a.cfg.FIAS.Charges {
		a.change(rec.Src, false, func(r *Room) { r.Charges = append(r.Charges, c) })
		return
	}
	secs := int(talk.Round(time.Second) / time.Second)
	du := fmt.Sprintf("%02d%02d%02d", secs/3600, secs/60%60, secs%60)
	if err := a.charge(rec.Src, c, "PT", "T", "DD", digits, "DU", du); err != nil {
		a.log.Warn("app.hotel: the call charge is not kept", "room", rec.Src, "err", err)
	}
}

// poster sends the postings to the PMS one at a time, in order, while
// the link is active.
func (a *App) poster(ctx context.Context) {
	for {
		a.mu.Lock()
		var p *posting
		if len(a.st.Postings) > 0 {
			p = &a.st.Postings[0]
		}
		a.mu.Unlock()
		if p == nil || !a.link.Alive() {
			select {
			case <-ctx.Done():
				return
			case <-a.link.wake:
			case <-time.After(time.Minute):
			}
			continue
		}
		status, err := a.link.post(ctx, record{ID: "PS", Fields: p.Fields, order: p.Order})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.log.Warn("app.hotel: posting", "room", p.Room, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
			continue
		}
		if status != "OK" {
			a.log.Warn("app.hotel: the PMS refused a posting", "room", p.Room, "status", status, "posting", p.Fields["P#"])
		}
		room, at := p.Room, p.Charge
		a.change(room, true, func(r *Room) {
			// The guest can have checked out: then the charge is gone.
			for i := range r.Charges {
				if status == "OK" && r.Charges[i].Time.Equal(at) {
					r.Charges[i].Posted = true
				}
			}
			a.st.Postings = a.st.Postings[1:]
		})
	}
}

// fromPMS handles a data record from the PMS.
func (a *App) fromPMS(r record) {
	ctx := context.Background()
	room := r.Fields["RN"]
	if room == "" {
		return
	}
	var err error
	switch r.ID {
	case "GI":
		err = a.CheckIn(ctx, room, Guest{Name: r.Fields["GN"], Reservation: r.Fields["G#"], Language: r.Fields["GL"], COS: r.Fields["CS"]}, true)
	case "GO":
		_, err = a.CheckOut(ctx, room)
	case "GC":
		if old := r.Fields["RO"]; old != "" && old != room {
			err = a.Move(ctx, old, room)
		}
		if err == nil {
			err = a.change(room, true, func(rm *Room) {
				rm.Guest = cmp.Or(r.Fields["GN"], rm.Guest)
				rm.Language = cmp.Or(r.Fields["GL"], rm.Language)
				rm.Reservation = cmp.Or(r.Fields["G#"], rm.Reservation)
				if cos := r.Fields["CS"]; validCOS(cos) {
					rm.COS = cos
				}
			})
		}
	case "RE":
		err = a.change(room, false, func(rm *Room) {
			if cos := r.Fields["CS"]; validCOS(cos) {
				rm.COS = cos
			}
			if r.has("DN") {
				rm.DND = r.Fields["DN"] == "Y"
			}
			if r.has("ML") {
				rm.Message = r.Fields["ML"] == "Y"
			}
		})
		if err == nil && r.has("DN") && a.features != nil {
			f, _ := a.features.UserFeatures(ctx, room)
			f.DND = r.Fields["DN"] == "Y"
			err = a.features.SetUserFeatures(ctx, room, f)
		}
	case "WR":
		err = a.setWake(room, r)
	case "WC":
		a.clearWake(room, r)
	}
	if err != nil {
		a.log.Warn("app.hotel: a record from the PMS failed", "record", r.ID, "room", room, "err", err)
	}
}

// setWake adds a wake-up call for a WR record.
func (a *App) setWake(room string, r record) error {
	a.mu.Lock()
	w := a.waker
	a.mu.Unlock()
	at, ok := parseStamp(r, time.Local)
	if w == nil || !ok {
		return errors.New("no wake-up calls (app.wakeup), or a bad time")
	}
	id, err := w.Add(wakeup.Call{User: room, At: at, Tag: "hotel"})
	if err == nil {
		a.mu.Lock()
		a.wakes[id] = at
		a.mu.Unlock()
	}
	return err
}

// clearWake removes the wake-up calls of a WC record: the call at its
// time, or all calls of the room with no time.
func (a *App) clearWake(room string, r record) {
	a.mu.Lock()
	w := a.waker
	a.mu.Unlock()
	if w == nil {
		return
	}
	at, timed := parseStamp(r, time.Local)
	for _, c := range w.Calls() {
		a.mu.Lock()
		wake, ours := a.wakes[c.ID]
		a.mu.Unlock()
		if c.User == room && c.Tag == "hotel" && ours && (!timed || wake.Equal(at)) {
			w.Remove(c.ID)
			a.mu.Lock()
			delete(a.wakes, c.ID)
			a.mu.Unlock()
		}
	}
}

// wakeResult sends the result of a wake-up call from the PMS back to
// the PMS (WA). Only the first result of a call goes: a snooze is not
// a new result.
func (a *App) wakeResult(res wakeup.Result) {
	if res.Tag != "hotel" {
		return
	}
	a.mu.Lock()
	at, ok := a.wakes[res.ID]
	delete(a.wakes, res.ID)
	a.mu.Unlock()
	if !ok || a.link == nil {
		return
	}
	status := "OK"
	if res.Result == wakeup.ResultNoAnswer {
		status = "NR"
	}
	da, ti := stamp(at)
	if err := a.link.send(newRecord("WA", "RN", res.User, "DA", da, "TI", ti, "AS", status)); err != nil {
		a.log.Warn("app.hotel: the wake-up result did not go to the PMS", "room", res.User, "err", err)
	}
}

// The texts of the feature codes.
const (
	textMaid    = "Room status set."
	textMinibar = "Minibar charge added."
	textFailed  = "That did not work."
)

// Run is the feature code of a room phone. The room is the caller.
//
//   - args: "maid" and the status (1 to 6), for example from
//     "${EXTEN:3}" of "*413"; or "minibar" and the article, with an
//     optional "*" and count, for example "1450*2".
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	c := call.Caller()
	if !c.Authenticated || c.Trunk != "" || len(args) < 2 {
		return call.Hangup(ctx, 21) // call rejected
	}
	room, err := c.User, error(nil)
	switch args[0] {
	case "maid":
		n, _ := strconv.Atoi(args[1])
		err = a.SetMaid(room, n, room)
	case "minibar":
		article, count, _ := strings.Cut(args[1], "*")
		n := 1
		if count != "" {
			n, _ = strconv.Atoi(count)
		}
		err = a.AddMinibar(room, article, n)
	default:
		err = fmt.Errorf("app.hotel: no function %q", args[0])
	}
	text := map[string]string{"maid": textMaid, "minibar": textMinibar}[args[0]]
	if err != nil {
		a.log.Info("app.hotel: feature code", "room", room, "args", args, "err", err)
		text = textFailed
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	src := tone.Beep.Source()
	if a.speaker != nil {
		if s, err := prompt.SpeakOrBeep(ctx, a.speaker, text, a.log); err == nil && s != nil {
			src = s
		}
	}
	tone.NewPlayer(call.Media()).Play(ctx, src, 0)
	return call.Hangup(ctx, 16)
}

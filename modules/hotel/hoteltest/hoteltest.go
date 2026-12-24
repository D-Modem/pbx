// Package hoteltest has a fake of the rooms of app.hotel, for the
// tests of the GUI and the API.
package hoteltest

import (
	"context"
	"sync"
	"time"

	"github.com/D-Modem/pbx/modules/hotel"
)

// Fake is the rooms of a hotel with rooms 101 and 102. Room 102 has
// the guest Ann Smith with one minibar charge. The currency is EUR,
// and the link to the PMS is active.
type Fake struct {
	mu    sync.Mutex
	rooms map[string]*hotel.Room
}

// New returns a Fake.
func New() *Fake {
	return &Fake{rooms: map[string]*hotel.Room{
		"101": {Number: "101", COS: "0"},
		"102": {Number: "102", Guest: "Ann Smith", COS: "3", Maid: 2, Since: time.Now(),
			Charges: []hotel.Charge{{Time: time.Now(), Kind: hotel.ChargeMinibar, Text: "Water", Count: 2, Amount: 5000, Posted: true}}},
	}}
}

// Room returns a copy of one room.
func (f *Fake) Room(n string) hotel.Room {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.rooms[n]; r != nil {
		return *r
	}
	return hotel.Room{}
}

// Rooms returns the two rooms.
func (f *Fake) Rooms() []hotel.Room { return []hotel.Room{f.Room("101"), f.Room("102")} }

// change runs fn on a room; ErrNoRoom if it does not exist.
func (f *Fake) change(n string, fn func(r *hotel.Room)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rooms[n]
	if r == nil {
		return hotel.ErrNoRoom
	}
	fn(r)
	return nil
}

// CheckIn sets the guest name and language.
func (f *Fake) CheckIn(_ context.Context, n string, g hotel.Guest) error {
	return f.change(n, func(r *hotel.Room) { r.Guest, r.Language = g.Name, g.Language })
}

// CheckOut empties the room and returns its charges.
func (f *Fake) CheckOut(_ context.Context, n string) (c []hotel.Charge, err error) {
	err = f.change(n, func(r *hotel.Room) { c = r.Charges; *r = hotel.Room{Number: n, COS: "0"} })
	return c, err
}

// SetCOS sets the class of service.
func (f *Fake) SetCOS(n, cos string) error { return f.change(n, func(r *hotel.Room) { r.COS = cos }) }

// SetMaid sets the maid status.
func (f *Fake) SetMaid(n string, m int, _ string) error {
	return f.change(n, func(r *hotel.Room) { r.Maid = m })
}

// Currency returns "EUR".
func (f *Fake) Currency() string { return "EUR" }

// Linked returns true.
func (f *Fake) Linked() bool { return true }

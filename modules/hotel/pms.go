package hotel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// The hotel software (the PMS) connects through a driver. A driver
// knows one protocol or API, for example FIAS or the API of a cloud
// PMS. The app does not know the protocol: it gets Events from the
// driver, and gives it Postings, maid statuses and wake-up results.

// The kinds of an Event.
const (
	EventLink      = "link"       // the link became active: send the postings that wait
	EventCheckIn   = "check-in"   // a guest checks in to Room
	EventCheckOut  = "check-out"  // the guest of Room checks out
	EventChange    = "change"     // the guest data of Room change; From is the old room of a move
	EventRoom      = "room"       // the class of service, do not disturb or the message lamp of Room change
	EventWakeSet   = "wake-set"   // a wake-up call at Wake
	EventWakeClear = "wake-clear" // remove the wake-up call at Wake; all calls of Room if Wake is zero
)

// Event is one change from the PMS.
type Event struct {
	Kind  string
	Room  string
	From  string    // EventChange: the old room of a room move; empty for none
	Guest Guest     // EventCheckIn and EventChange: empty fields keep their values
	COS   string    // EventRoom: the class of service; empty for no change
	DND   *bool     // EventRoom: do not disturb; nil for no change
	Lamp  *bool     // EventRoom: the message lamp; nil for no change
	Wake  time.Time // EventWakeSet and EventWakeClear
}

// Posting is one charge for the bill of a guest.
type Posting struct {
	Seq         int           `json:"seq"`                   // the number of the posting, 1 to 9999
	Room        string        `json:"room"`                  // the room number
	Reservation string        `json:"reservation,omitempty"` // the reservation of the guest at the charge
	Time        time.Time     `json:"time"`                  // the time of the charge
	Kind        string        `json:"kind"`                  // ChargeCall or ChargeMinibar
	Text        string        `json:"text"`                  // the name of the article, or the number of the call
	Number      string        `json:"number,omitempty"`      // a call: the digits of the number
	Talk        time.Duration `json:"talk,omitempty"`        // a call: the talk time
	Article     string        `json:"article,omitempty"`     // minibar: the article number
	Count       int           `json:"count,omitempty"`       // minibar: the number of articles
	Amount      int64         `json:"amount,omitempty"`      // in 1/1000 of Currency; 0: the PMS sets the price
	Currency    string        `json:"currency,omitempty"`
}

// ErrRefused is the error of a posting that the PMS refused. The app
// does not send it again.
var ErrRefused = errors.New("hotel: the PMS refused the posting")

// Driver is the link to one PMS.
type Driver interface {
	// Run keeps the link until ctx ends, and gives each change from the
	// PMS to handle. It connects again after an error.
	Run(ctx context.Context, handle func(Event))
	// Alive tells if the link is up.
	Alive() bool
	// Post sends one charge. ErrRefused (or an error that wraps it):
	// the PMS refused it. Another error: try again later.
	Post(ctx context.Context, p Posting) error
	// Maid sends the maid status of a room (1 to 6, see MaidText).
	//
	//   - by: the user that set it; empty for none.
	Maid(ctx context.Context, room string, status int, by string) error
	// WakeResult sends the result of a wake-up call that the PMS set.
	//
	//   - at: the time of the call, as the PMS set it.
	WakeResult(ctx context.Context, room string, at time.Time, answered bool) error
}

// noMaid and noWake are mixins for a driver whose PMS does not take
// maid statuses or wake-up results: they do nothing.
type (
	noMaid struct{}
	noWake struct{}
)

func (noMaid) Maid(context.Context, string, int, string) error { return nil }

func (noWake) WakeResult(context.Context, string, time.Time, bool) error { return nil }

// NewDriver makes a driver from the "pms" configuration, without the
// "type" key that selected it.
//
//   - raw: the "pms" object of the configuration.
//   - log: the logger of the app.
type NewDriver func(raw json.RawMessage, log *slog.Logger) (Driver, error)

var (
	driversMu sync.Mutex
	drivers   = map[string]NewDriver{}
)

// RegisterDriver adds a kind of PMS link. A package calls it from init.
//
//   - name: the "type" of the "pms" configuration, for example "fias".
func RegisterDriver(name string, f NewDriver) {
	driversMu.Lock()
	defer driversMu.Unlock()
	if _, dup := drivers[name]; dup {
		panic("hotel: driver " + name + " registered twice")
	}
	drivers[name] = f
}

// Drivers returns the names of the kinds of PMS link, sorted.
func Drivers() []string {
	driversMu.Lock()
	defer driversMu.Unlock()
	names := make([]string, 0, len(drivers))
	for n := range drivers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// openDriver makes the driver of a "pms" configuration.
func openDriver(raw json.RawMessage, log *slog.Logger) (Driver, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf(`app.hotel: "pms": %w`, err)
	}
	driversMu.Lock()
	f := drivers[head.Type]
	driversMu.Unlock()
	if f == nil {
		return nil, fmt.Errorf(`app.hotel: "pms": the type %q is not one of %v`, head.Type, Drivers())
	}
	d, err := f(raw, log)
	if err != nil {
		return nil, fmt.Errorf(`app.hotel: "pms" %s: %w`, head.Type, err)
	}
	return d, nil
}

// decodeDriver reads the configuration of a driver, and refuses an
// unknown key, so that a mistyped setting is not lost. The "type" key
// is allowed.
//
//   - v: a pointer to the configuration struct of the driver.
func decodeDriver(raw json.RawMessage, v any) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	delete(m, "type")
	b, _ := json.Marshal(m)
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// boolPtr returns a pointer to b, for the fields of an Event.
func boolPtr(b bool) *bool { return &b }

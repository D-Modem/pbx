package main

import (
	"context"
	"errors"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/hotel"
	"github.com/D-Modem/pbx/modules/intercept"
	"github.com/D-Modem/pbx/modules/wakeup"
	"github.com/D-Modem/pbx/service/prepaid"
)

// errNoHotel tells that no route uses app.hotel.
var errNoHotel = errors.New("no route uses app.hotel")

// hotelLink connects app.hotel to the dialplan, the call records, the
// wake-up calls, the GUI and the API. It finds the app at each use,
// because a reload can load it.
type hotelLink struct{ dp *core.Dialplan }

// app returns app.hotel, if a route uses it. It also gives app.hotel
// the wake-up calls of app.wakeup, the first time that both are
// loaded.
func (l hotelLink) app() (*hotel.App, bool) {
	a, _ := l.dp.App("app.hotel")
	h, ok := a.(*hotel.App)
	if ok && !h.HasWaker() {
		if w, _ := l.dp.App("app.wakeup"); w != nil {
			if w, ok := w.(*wakeup.App); ok {
				h.SetWaker(w)
			}
		}
	}
	return h, ok
}

// loaded tells if a route uses app.hotel.
func (l hotelLink) loaded() bool {
	_, ok := l.app()
	return ok
}

// UserContext returns the context of a room (core.Restrictor).
func (l hotelLink) UserContext(user string) (string, bool) {
	if h, ok := l.app(); ok {
		return h.UserContext(user)
	}
	return "", false
}

// RecordCall gives a call record to app.hotel, for the charges
// (module.CallRecorder).
func (l hotelLink) RecordCall(r module.CallRecord) {
	if h, ok := l.app(); ok {
		h.RecordCall(r)
	}
}

// Rooms returns the rooms (web.Hotel, api.Hotel).
func (l hotelLink) Rooms() []hotel.Room {
	if h, ok := l.app(); ok {
		return h.Rooms()
	}
	return nil
}

// CheckIn puts a guest in a room that exists (web.Hotel, api.Hotel).
func (l hotelLink) CheckIn(ctx context.Context, room string, g hotel.Guest) error {
	h, ok := l.app()
	if !ok {
		return errNoHotel
	}
	return h.CheckIn(ctx, room, g, false)
}

// CheckOut makes a room vacant and returns its charges (web.Hotel,
// api.Hotel).
func (l hotelLink) CheckOut(ctx context.Context, room string) ([]hotel.Charge, error) {
	h, ok := l.app()
	if !ok {
		return nil, errNoHotel
	}
	return h.CheckOut(ctx, room)
}

// SetCOS changes the class of service of a room (web.Hotel, api.Hotel).
func (l hotelLink) SetCOS(room, cos string) error {
	h, ok := l.app()
	if !ok {
		return errNoHotel
	}
	return h.SetCOS(room, cos)
}

// SetMaid sets the maid status of a room (web.Hotel, api.Hotel).
func (l hotelLink) SetMaid(room string, status int, by string) error {
	h, ok := l.app()
	if !ok {
		return errNoHotel
	}
	return h.SetMaid(room, status, by)
}

// Currency returns the currency of the charges (web.Hotel, api.Hotel).
func (l hotelLink) Currency() string {
	if h, ok := l.app(); ok {
		return h.Currency()
	}
	return ""
}

// Linked tells if the link to the PMS is active (web.Hotel, api.Hotel).
func (l hotelLink) Linked() bool {
	h, ok := l.app()
	return ok && h.Linked()
}

// prepaidStore returns a function that finds the accounts of
// app.prepaid at each use, because a reload can load the app. The
// function returns nil if no route uses app.prepaid.
//
//   - dp: the dialplan.
func prepaidStore(dp *core.Dialplan) func() *prepaid.Store {
	return func() *prepaid.Store {
		a, _ := dp.App("app.prepaid")
		if p, ok := a.(interface{ Prepaid() *prepaid.Store }); ok {
			return p.Prepaid()
		}
		return nil
	}
}

// changedNumbers returns a function that finds the changed numbers of
// app.intercept at each use, because a reload can load the app. The
// function returns nil if no route uses app.intercept.
//
//   - dp: the dialplan.
func changedNumbers(dp *core.Dialplan) func() *intercept.Changes {
	return func() *intercept.Changes {
		if a, ok := dp.App("app.intercept"); ok {
			if i, ok := a.(*intercept.App); ok {
				return i.Changes()
			}
		}
		return nil
	}
}

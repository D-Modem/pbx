package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/D-Modem/pbx/modules/hotel"
)

// Hotel is the rooms of app.hotel, for the hotel page.
type Hotel interface {
	Rooms() []hotel.Room
	CheckIn(ctx context.Context, room string, g hotel.Guest) error
	CheckOut(ctx context.Context, room string) ([]hotel.Charge, error)
	SetCOS(room, cos string) error
	SetMaid(room string, status int, by string) error
	Currency() string
	Linked() bool
}

// hotelRoutes registers the hotel pages, if the GUI has the rooms.
func (s *Server) hotelRoutes() {
	if s.deps.Hotel == nil {
		return
	}
	s.mux.HandleFunc("GET /hotel", s.auth(s.hotelPage))
	s.mux.HandleFunc("POST /hotel/checkin", s.auth(s.checkIn))
	s.mux.HandleFunc("POST /hotel/checkout", s.auth(s.checkOut))
	s.mux.HandleFunc("POST /hotel/room", s.auth(s.setRoom))
}

// hotelView is the data of the hotel page.
type hotelView struct {
	Rooms    []hotel.Room
	Linked   bool     // the link to the PMS is active
	COS      []string // the classes of service, for the selects
	Maid     []int    // the maid statuses, for the selects
	Currency string
}

// folioView is the data of the page after a check-out.
type folioView struct {
	Room     string
	Charges  []hotel.Charge
	Total    int64 // in 1/1000 of the currency
	Currency string
}

// The notices of the hotel page.
var hotelNotices = map[string]string{
	"in":   "The guest is checked in.",
	"room": "The room is changed.",
}

// hotelPage shows the rooms: the guest, the class of service, the maid
// status and the charges, with check-in and check-out.
func (s *Server) hotelPage(w http.ResponseWriter, r *http.Request) {
	h := s.deps.Hotel
	v := hotelView{Rooms: h.Rooms(), Linked: h.Linked(), COS: []string{"0", "1", "2", "3"}, Maid: []int{1, 2, 3, 4, 5, 6}, Currency: h.Currency()}
	s.render(w, r, "hotel", page{Title: "Hotel", Notice: hotelNotices[r.URL.Query().Get("done")], Error: r.URL.Query().Get("error"), Status: v})
}

// hotelDone shows the hotel page again, with a notice or an error.
func (s *Server) hotelDone(w http.ResponseWriter, r *http.Request, done string, err error) {
	q := "?done=" + done
	if err != nil {
		q = "?error=" + url.QueryEscape(err.Error())
	}
	http.Redirect(w, r, "/hotel"+q, http.StatusSeeOther)
}

// checkIn puts the guest of the form in a room.
func (s *Server) checkIn(w http.ResponseWriter, r *http.Request) {
	g := hotel.Guest{Name: r.PostFormValue("name"), Language: r.PostFormValue("language"), COS: r.PostFormValue("cos")}
	s.hotelDone(w, r, "in", s.deps.Hotel.CheckIn(r.Context(), r.PostFormValue("room"), g))
}

// checkOut makes a room vacant and shows the charges of the stay.
func (s *Server) checkOut(w http.ResponseWriter, r *http.Request) {
	room := r.PostFormValue("room")
	charges, err := s.deps.Hotel.CheckOut(r.Context(), room)
	if err != nil {
		s.hotelDone(w, r, "", err)
		return
	}
	v := folioView{Room: room, Charges: charges, Currency: s.deps.Hotel.Currency()}
	for _, c := range charges {
		v.Total += c.Amount
	}
	s.render(w, r, "folio", page{Title: "Hotel", Notice: "The guest is checked out.", Status: v})
}

// setRoom changes the class of service and the maid status of a room.
func (s *Server) setRoom(w http.ResponseWriter, r *http.Request) {
	room := r.PostFormValue("room")
	err := s.deps.Hotel.SetCOS(room, r.PostFormValue("cos"))
	if m := r.PostFormValue("maid"); err == nil && m != "" && m != "0" {
		n, _ := strconv.Atoi(m)
		err = s.deps.Hotel.SetMaid(room, n, "")
	}
	s.hotelDone(w, r, "room", err)
}

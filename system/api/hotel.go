package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/D-Modem/pbx/modules/hotel"
)

// Hotel is the rooms of app.hotel, for the room endpoints. It has the
// same methods as web.Hotel.
type Hotel interface {
	Rooms() []hotel.Room
	CheckIn(ctx context.Context, room string, g hotel.Guest) error
	CheckOut(ctx context.Context, room string) ([]hotel.Charge, error)
	SetCOS(room, cos string) error
	SetMaid(room string, status int, by string) error
	Currency() string
	Linked() bool
}

// roomsReply is the body of GET /api/v1/rooms.
type roomsReply struct {
	Linked   bool         `json:"linked"` // the link to the PMS is active
	Currency string       `json:"currency"`
	Rooms    []hotel.Room `json:"rooms"`
}

// roomReq is the body of PUT /api/v1/rooms/{room}.
type roomReq struct {
	COS  string `json:"cos"`  // the class of service, "0" to "3"; empty keeps it
	Maid int    `json:"maid"` // the maid status, 1 to 6; 0 keeps it
}

// hotelOf returns the rooms, or answers 501 if there is no app.hotel.
func (s *Server) hotelOf(w http.ResponseWriter) (Hotel, bool) {
	if s.deps.Hotel == nil {
		notImplemented(w)
	}
	return s.deps.Hotel, s.deps.Hotel != nil
}

// decodeBody reads a small JSON body into v, and answers 400 if it is
// not valid.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return false
	}
	return true
}

// roomError answers the error of a room change: 404 for a room that
// does not exist, else 400.
func roomError(w http.ResponseWriter, err error) {
	if errors.Is(err, hotel.ErrNoRoom) {
		writeError(w, http.StatusNotFound, "no such room")
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

// rooms answers GET /api/v1/rooms: the rooms and their guests.
func (s *Server) rooms(w http.ResponseWriter, r *http.Request) {
	h, ok := s.hotelOf(w)
	if !ok {
		return
	}
	rooms := h.Rooms()
	if rooms == nil {
		rooms = []hotel.Room{}
	}
	writeJSON(w, http.StatusOK, roomsReply{Linked: h.Linked(), Currency: h.Currency(), Rooms: rooms})
}

// checkIn answers POST /api/v1/rooms/{room}/checkin with a guest.
func (s *Server) checkIn(w http.ResponseWriter, r *http.Request) {
	h, ok := s.hotelOf(w)
	var g hotel.Guest
	if !ok || !decodeBody(w, r, &g) {
		return
	}
	if err := h.CheckIn(r.Context(), r.PathValue("room"), g); err != nil {
		roomError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkOut answers POST /api/v1/rooms/{room}/checkout with the charges
// of the stay.
func (s *Server) checkOut(w http.ResponseWriter, r *http.Request) {
	h, ok := s.hotelOf(w)
	if !ok {
		return
	}
	charges, err := h.CheckOut(r.Context(), r.PathValue("room"))
	if err != nil {
		roomError(w, err)
		return
	}
	if charges == nil {
		charges = []hotel.Charge{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"charges": charges})
}

// setRoom answers PUT /api/v1/rooms/{room}: the class of service and
// the maid status.
func (s *Server) setRoom(w http.ResponseWriter, r *http.Request) {
	h, ok := s.hotelOf(w)
	var req roomReq
	if !ok || !decodeBody(w, r, &req) {
		return
	}
	room := r.PathValue("room")
	var err error
	if req.COS != "" {
		err = h.SetCOS(room, req.COS)
	}
	if err == nil && req.Maid != 0 {
		err = h.SetMaid(room, req.Maid, "api")
	}
	if err != nil {
		roomError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

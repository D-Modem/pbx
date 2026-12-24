package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// phoneRoomRoutes registers the conference rooms of the user portal:
// the owner of a room sets its PIN, locks it, and mutes or removes its
// members.
func (s *Server) phoneRoomRoutes() {
	if s.deps.Conferences == nil {
		return
	}
	s.mux.HandleFunc("POST /phone/rooms/{room}/pin", s.phoneAuth(s.phoneRoom(s.phoneRoomPIN)))
	s.mux.HandleFunc("POST /phone/rooms/{room}/lock", s.phoneAuth(s.phoneRoom(s.phoneRoomLock)))
	s.mux.HandleFunc("POST /phone/rooms/{room}/{id}", s.phoneAuth(s.phoneRoom(func(w http.ResponseWriter, r *http.Request, user string) {
		s.memberAction(w, r, user, "/phone")
	})))
}

// phoneRoom lets a request through only for the owner of the room of
// the path. Another user gets 404, as for a room that does not exist.
func (s *Server) phoneRoom(next func(w http.ResponseWriter, r *http.Request, user string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, room := phoneUser(r).Number, r.PathValue("room")
		if !slices.ContainsFunc(s.deps.Conferences.Owned(user), func(o OwnedRoom) bool { return o.Name == room }) {
			http.NotFound(w, r)
			return
		}
		next(w, r, user)
	}
}

// phoneRoomPIN sets the PIN of the form "pin" on a room.
func (s *Server) phoneRoomPIN(w http.ResponseWriter, r *http.Request, user string) {
	room, pin := r.PathValue("room"), strings.TrimSpace(r.PostFormValue("pin"))
	if err := s.deps.Conferences.SetPIN(user, room, pin); err != nil {
		http.Redirect(w, r, "/phone?error="+url.QueryEscape("The PIN is not changed: "+err.Error()), http.StatusSeeOther)
		return
	}
	s.deps.Log.Info("web: user portal: room PIN changed", "user", user, "room", room)
	http.Redirect(w, r, "/phone?done=pin", http.StatusSeeOther)
}

// phoneRoomLock locks or unlocks a room, as the form "lock" ("1" or
// "0") tells.
func (s *Server) phoneRoomLock(w http.ResponseWriter, r *http.Request, user string) {
	room, on := r.PathValue("room"), r.PostFormValue("lock") == "1"
	if err := s.deps.Conferences.SetLocked(user, room, on); err != nil {
		http.Redirect(w, r, "/phone?error="+url.QueryEscape("No change: "+err.Error()), http.StatusSeeOther)
		return
	}
	done := "unlocked"
	if on {
		done = "locked"
	}
	s.deps.Log.Info("web: user portal: room "+done, "user", user, "room", room)
	http.Redirect(w, r, "/phone?done="+done, http.StatusSeeOther)
}

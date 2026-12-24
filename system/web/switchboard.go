package web

import (
	"net/http"
	"strings"
)

// Lamp states of a switchboard key.
const (
	lampOffline = "offline" // no phone is registered
	lampIdle    = "idle"    // registered, with no call
	lampBusy    = "busy"    // in a call
	lampDND     = "dnd"     // do not disturb is on
)

// lamp is one extension on the switchboard.
type lamp struct {
	Number string // the number to dial
	Name   string // the name of the extension
	State  string // one of the lamp states: offline, idle, busy or dnd
}

// boardView is the data of the switchboard page.
type boardView struct {
	Lamps []lamp
	Calls []Call
	Move  bool // the switchboard can move calls (Deps.Redirect)
}

// switchboardRoutes registers the operator panel, if the GUI has the
// active calls.
func (s *Server) switchboardRoutes() {
	if s.deps.Calls == nil {
		return
	}
	s.mux.HandleFunc("GET /switchboard", s.auth(s.switchboard))
	s.mux.HandleFunc("POST /switchboard/move", s.auth(s.moveCall))
	s.mux.HandleFunc("POST /switchboard/end", s.auth(s.endCall("/switchboard")))
}

// switchboard shows the operator panel: a lamp for each extension, and
// the calls that run now. The operator moves a call with drag and drop
// onto a lamp, or types a number, for example a parking space.
func (s *Server) switchboard(w http.ResponseWriter, r *http.Request) {
	p := page{Title: "Switchboard", Notice: notices[r.URL.Query().Get("done")]}
	exts, err := s.deps.Store.ListExtensions(r.Context(), s.deps.Tenant)
	if err != nil {
		p.Error = err.Error()
	}
	v := boardView{Calls: s.deps.Calls(), Move: s.deps.Redirect != nil}
	for _, e := range exts {
		if !e.Enabled {
			continue
		}
		v.Lamps = append(v.Lamps, lamp{Number: e.Number, Name: e.Name, State: s.lampState(r, e.Number, e.SIPUser)})
	}
	p.Status = v
	s.render(w, r, "switchboard", p)
}

// lampState returns the lamp state of an extension. Do not disturb
// comes first, then a call, then the registration.
//
//   - number: the number of the extension, for its settings.
//   - user: the SIP user of the extension, for its registration and
//     its calls.
func (s *Server) lampState(r *http.Request, number, user string) string {
	if f := s.deps.Features; f != nil {
		if uf, err := f.UserFeatures(r.Context(), number); err == nil && uf.DND {
			return lampDND
		}
	}
	if s.deps.InCall != nil && s.deps.InCall(user) {
		return lampBusy
	}
	if s.deps.Registered != nil {
		if _, ok := s.deps.Registered(user); !ok {
			return lampOffline
		}
	}
	return lampIdle
}

// moveCall moves the call with the ID in the form to the number in the
// form.
func (s *Server) moveCall(w http.ResponseWriter, r *http.Request) {
	done := "gone"
	if exten := strings.TrimSpace(r.PostFormValue("exten")); exten != "" && s.deps.Redirect != nil && s.deps.Redirect(r.PostFormValue("id"), exten) {
		done = "moved"
	}
	http.Redirect(w, r, "/switchboard?done="+done, http.StatusSeeOther)
}

package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Team is presence and team chat for the user portal: the SIP channel.
type Team interface {
	// Status returns the presence of a SIP user: "open" or "closed",
	// and the note.
	Status(user string) (basic, note string)
	// SetStatus sets the published status of a SIP user for a time.
	// An empty note removes it.
	SetStatus(user, basic, note string, d time.Duration)
	// Rooms returns the chat rooms of a SIP user.
	Rooms(user string) []string
	// Chat sends a text message from a SIP user to a user or a room.
	Chat(ctx context.Context, from, name, to, text string) error
}

// teamMember is one colleague on the team page.
type teamMember struct {
	Number, Name string
	Lamp         string // lampIdle, lampBusy, lampDND or lampOffline
	Note         string
}

// teamView is the data of the team page.
type teamView struct {
	Members []teamMember
	Rooms   []string
	Note    string // the status of the user
	Lamp    string
	Notes   []string // the statuses to choose from
}

// teamNotes are the statuses that the user can choose on the team page.
var teamNotes = []string{"Away", "In a meeting", "Busy", "Out of the office"}

// maxStatusHours is the longest status that the team page sets.
const maxStatusHours = 12

// teamNotices are the notices of the team page, by the "done" value.
var teamNotices = map[string]string{
	"status": "Your status is changed.",
	"sent":   "The message is sent.",
}

// teamRoutes registers the team page of the user portal.
func (s *Server) teamRoutes() {
	if s.deps.Team == nil {
		return
	}
	s.mux.HandleFunc("GET /phone/team", s.phoneAuth(s.teamPage))
	s.mux.HandleFunc("POST /phone/status", s.phoneAuth(s.teamStatus))
	s.mux.HandleFunc("POST /phone/chat", s.phoneAuth(s.teamChat))
}

// lampOf returns the lamp of a presence status.
func lampOf(basic, note string) string {
	switch {
	case basic == "closed":
		return lampOffline
	case note == "On the phone":
		return lampBusy
	case note == "Do not disturb":
		return lampDND
	}
	return lampIdle
}

// teamPage shows the presence of each extension, the status of the
// user, and a form that sends a message to a colleague or a room.
func (s *Server) teamPage(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	q := r.URL.Query()
	p := page{Title: "Team", Phone: true, Notice: teamNotices[q.Get("done")], Error: q.Get("error")}
	exts, err := s.deps.Store.ListExtensions(r.Context(), s.deps.Tenant)
	if err != nil {
		s.deps.Log.Error("web: team page", "err", err)
		p.Error = "The extensions are not available: " + err.Error()
	}
	v := teamView{Rooms: s.deps.Team.Rooms(e.SIPUser), Notes: teamNotes}
	basic, note := s.deps.Team.Status(e.SIPUser)
	v.Note, v.Lamp = note, lampOf(basic, note)
	for _, x := range exts {
		if !x.Enabled || x.Number == e.Number {
			continue
		}
		b, n := s.deps.Team.Status(x.SIPUser)
		v.Members = append(v.Members, teamMember{Number: x.Number, Name: x.Name, Lamp: lampOf(b, n), Note: n})
	}
	p.Item = v
	s.render(w, r, "team", p)
}

// teamStatus sets the status of the user from the form: "note" (empty
// for none) and "hours".
func (s *Server) teamStatus(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	note := strings.TrimSpace(r.PostFormValue("note"))
	if len(note) > 64 {
		note = note[:64]
	}
	hours, err := strconv.Atoi(r.PostFormValue("hours"))
	if err != nil || hours < 1 || hours > maxStatusHours {
		hours = 1
	}
	s.deps.Team.SetStatus(e.SIPUser, "open", note, time.Duration(hours)*time.Hour)
	s.deps.Log.Info("web: user portal: status", "user", e.Number, "note", note)
	http.Redirect(w, r, "/phone/team?done=status", http.StatusSeeOther)
}

// teamChat sends the message of the form ("to" and "text").
func (s *Server) teamChat(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	to, text := strings.TrimSpace(r.PostFormValue("to")), strings.TrimSpace(r.PostFormValue("text"))
	if to == "" || text == "" {
		http.Redirect(w, r, "/phone/team?error="+url.QueryEscape("Choose a person or a room, and type a message."), http.StatusSeeOther)
		return
	}
	if err := s.deps.Team.Chat(r.Context(), e.SIPUser, e.Name, to, text); err != nil {
		http.Redirect(w, r, "/phone/team?error="+url.QueryEscape("The message is not sent: "+err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/phone/team?done=sent", http.StatusSeeOther)
}

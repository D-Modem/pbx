package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/D-Modem/pbx/service/clients"
)

// onlineNotices are the notices of the online page.
var onlineNotices = map[string]string{
	"kicked": "D-PBX ends the session in the next few seconds.",
	"banned": "D-PBX ends the session in the next few seconds. The account is locked.",
}

// onlineRoutes registers the page of the sessions in progress, if the
// GUI has a client directory.
func (s *Server) onlineRoutes() {
	if s.deps.Clients == nil {
		return
	}
	s.mux.HandleFunc("GET /online", s.auth(s.onlineList))
	s.mux.HandleFunc("POST /online/{id}/kick", s.auth(s.onlineKick))
}

// onlineView is the data of the online page.
type onlineView struct {
	Sessions []clients.Online
	Now      time.Time
}

// onlineList shows the dial-up sessions in progress.
func (s *Server) onlineList(w http.ResponseWriter, r *http.Request) {
	list, err := s.deps.Clients.ListOnline(r.Context(), clients.OnlineStale)
	p := page{Title: "Online", Refresh: 5, Notice: onlineNotices[r.URL.Query().Get("done")], Error: r.URL.Query().Get("error")}
	if err != nil {
		s.deps.Log.Error("web: online", "err", err)
		p.Error = "The online list is not available: " + err.Error()
	}
	p.Items = onlineView{Sessions: list, Now: time.Now()}
	s.render(w, r, "online", p)
}

// onlineKick asks the process of a session to end it. With "lock" 1 in
// the form, it also locks the account of the client in the form
// "client", so that the client cannot call again.
func (s *Server) onlineKick(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	done := "kicked"
	err = s.deps.Clients.Kick(ctx, id)
	if name := r.PostFormValue("client"); err == nil && r.PostFormValue("lock") == "1" && name != "" {
		err, done = s.deps.Clients.SetLocked(ctx, name, true), "banned"
	}
	q := url.Values{"done": {done}}
	switch {
	case errors.Is(err, clients.ErrNotOnline):
		q = url.Values{"error": {"The session ended already."}}
	case err != nil:
		q = url.Values{"error": {err.Error()}}
	default:
		s.deps.Log.Info("web: session ended by a sysop", "id", id, "done", done)
	}
	http.Redirect(w, r, "/online?"+q.Encode(), http.StatusSeeOther)
}

package web

import (
	"net/http"
	"net/url"
	"time"

	"github.com/D-Modem/pbx/modules/intercept"
)

// changesRoutes registers the page of the changed numbers, if a route
// uses app.intercept. The GUI looks for the table at each request,
// because a reload can load the app.
func (s *Server) changesRoutes() {
	if s.deps.Changes == nil {
		return
	}
	s.mux.HandleFunc("GET /changed-numbers", s.auth(s.changesPage))
	s.mux.HandleFunc("POST /changed-numbers", s.auth(s.putChange))
	s.mux.HandleFunc("POST /changed-numbers/delete", s.auth(s.deleteChange))
}

// changesPage shows the table of changed numbers and the form to add
// one.
func (s *Server) changesPage(w http.ResponseWriter, r *http.Request) {
	c := s.deps.Changes()
	if c == nil {
		http.Error(w, "No route uses app.intercept.", http.StatusNotFound)
		return
	}
	notice := map[string]string{"put": "The number is saved.", "delete": "The number is removed."}[r.URL.Query().Get("done")]
	s.render(w, r, "changed-numbers", page{Title: "Changed numbers", Notice: notice, Error: r.URL.Query().Get("error"), Items: c.List()})
}

// changesDone shows the page again, with a notice or an error.
func (s *Server) changesDone(w http.ResponseWriter, r *http.Request, done string, err error) {
	q := "?done=" + done
	if err != nil {
		q = "?error=" + url.QueryEscape(err.Error())
	}
	http.Redirect(w, r, "/changed-numbers"+q, http.StatusSeeOther)
}

// putChange adds or replaces the changed number of the form. The end
// date is a day in local time; the change ends at the start of the
// next day.
func (s *Server) putChange(w http.ResponseWriter, r *http.Request) {
	c := s.deps.Changes()
	if c == nil {
		http.NotFound(w, r)
		return
	}
	ch := intercept.Change{Old: r.PostFormValue("old"), New: r.PostFormValue("new"),
		Connect: r.PostFormValue("connect") != "", Note: r.PostFormValue("note")}
	if d := r.PostFormValue("until"); d != "" {
		day, err := time.ParseInLocation(time.DateOnly, d, time.Local)
		if err != nil {
			s.changesDone(w, r, "", err)
			return
		}
		ch.Until = day.AddDate(0, 0, 1)
	}
	s.changesDone(w, r, "put", c.Put(ch))
}

// deleteChange removes the changed number of the form.
func (s *Server) deleteChange(w http.ResponseWriter, r *http.Request) {
	c := s.deps.Changes()
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.changesDone(w, r, "delete", c.Delete(r.PostFormValue("old")))
}

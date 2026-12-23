package web

import (
	"context"
	"net/http"
	"time"

	"github.com/D-Modem/pbx/system/updates"
)

// Updater looks for system updates and installs them
// (updates.Checker).
type Updater interface {
	State() updates.State
	Check(ctx context.Context) error
	Install(ctx context.Context) error
}

// updatesRoutes registers the updates page.
func (s *Server) updatesRoutes() {
	if s.deps.Updates == nil {
		return
	}
	s.mux.HandleFunc("GET /updates", s.auth(s.updatesPage))
	s.mux.HandleFunc("POST /updates/check", s.auth(s.updatesCheck))
	s.mux.HandleFunc("POST /updates/install", s.auth(s.updatesInstall))
}

// updatesPage shows the updates, the last check and the output of the
// last install. While an install runs, the page loads again every 5
// seconds.
func (s *Server) updatesPage(w http.ResponseWriter, r *http.Request) {
	st := s.deps.Updates.State()
	p := page{Title: "Updates", Item: st, Notice: notices[r.URL.Query().Get("done")], Error: st.Err}
	if st.Running {
		p.Refresh = 5
	}
	s.render(w, r, "updates", p)
}

// updatesCheck checks for updates now.
func (s *Server) updatesCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	s.deps.Updates.Check(ctx) // the page shows the error
	http.Redirect(w, r, "/updates?done=checked", http.StatusSeeOther)
}

// updatesInstall starts the install of the updates. It runs after the
// request ends; the page shows its progress.
func (s *Server) updatesInstall(w http.ResponseWriter, r *http.Request) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if err := s.deps.Updates.Install(ctx); err != nil {
			s.deps.Log.Warn("web: install of the updates", "err", err)
		}
	}()
	// Let the install start, so that the page shows it.
	for range 20 {
		if s.deps.Updates.State().Running {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	http.Redirect(w, r, "/updates?done=installing", http.StatusSeeOther)
}

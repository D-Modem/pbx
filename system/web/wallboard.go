package web

import (
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/D-Modem/pbx/service/metrics"
)

// wallAlert is the queue wait that the wallboard shows in red.
const wallAlert = time.Minute

// wallboardRoutes registers the wallboard, if the GUI has a source of
// snapshots.
func (s *Server) wallboardRoutes() {
	if s.deps.Wallboard == nil {
		return
	}
	s.mux.HandleFunc("GET /wallboard", s.wallboard)
}

// wallView is the data of the wallboard.
type wallView struct {
	metrics.Snapshot
	Waiting int           // the callers that wait in all queues
	Longest time.Duration // the longest wait in all queues
	Alert   time.Duration // a wait from this value shows in red
	Key     bool          // the page came with the wallboard key, not a session
	// Board is the agent leaderboard; nil with no queues or no call
	// records in the database.
	Board *leaderView
}

// wallboard shows the live state of the switch on one page that loads
// again every 5 seconds. An administrator session can see it, and so
// can a screen with ?key= the wallboard key of the configuration.
func (s *Server) wallboard(w http.ResponseWriter, r *http.Request) {
	_, _, loggedIn := s.sess.user(r)
	key := s.cfg.WallboardKey != "" && subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("key")), []byte(s.cfg.WallboardKey)) == 1
	if !loggedIn && !key {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	v := wallView{Snapshot: s.deps.Wallboard(), Alert: wallAlert, Key: key && !loggedIn, Board: s.leaderboard(r.Context(), r.URL.Query())}
	for _, q := range v.Queues {
		v.Waiting += q.Waiting
		v.Longest = max(v.Longest, q.Longest)
	}
	p := page{Title: "Wallboard", Refresh: 5, Status: v}
	if v.Key {
		p.User = "" // a screen on the wall: no menu
	}
	s.render(w, r, "wallboard", p)
}

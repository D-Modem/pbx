package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/service/clients"
)

// clientNotices are the notices of the clients page.
var clientNotices = map[string]string{
	"locked":   "The account is locked. The client cannot log in.",
	"unlocked": "The account is unlocked. The client can log in.",
	"added":    "The number is added.",
	"removed":  "The number is removed.",
}

// clientRoutes registers the clients pages, if the GUI has a client
// directory.
func (s *Server) clientRoutes() {
	if s.deps.Clients == nil {
		return
	}
	s.mux.HandleFunc("GET /clients", s.auth(s.clientList))
	s.mux.HandleFunc("GET /clients/{name}", s.auth(s.clientPage))
	s.mux.HandleFunc("POST /clients/{name}/lock", s.auth(s.clientLock))
	s.mux.HandleFunc("POST /clients/{name}/numbers", s.auth(s.clientNumber(true)))
	s.mux.HandleFunc("POST /clients/{name}/numbers/delete", s.auth(s.clientNumber(false)))
}

// clientView is the data of the clients page.
type clientView struct {
	Clients []clients.Client
	Query   string
	Pending bool // show only the locked accounts (sign-ups that wait)
	Waiting int  // the number of locked accounts
}

// clientList shows the clients. "q" finds a part of the name or of a
// number; "show=pending" shows only the locked accounts.
func (s *Server) clientList(w http.ResponseWriter, r *http.Request) {
	all, err := s.deps.Clients.List(r.Context())
	p := page{Title: "Clients", Notice: clientNotices[r.URL.Query().Get("done")]}
	if err != nil {
		s.deps.Log.Error("web: clients", "err", err)
		p.Error = "The client directory is not available: " + err.Error()
	}
	v := clientView{Query: strings.TrimSpace(r.URL.Query().Get("q")), Pending: r.URL.Query().Get("show") == "pending"}
	for _, c := range all {
		if c.Locked {
			v.Waiting++
		}
		if (v.Pending && !c.Locked) || !clientMatch(c, v.Query) {
			continue
		}
		v.Clients = append(v.Clients, c)
	}
	if e := r.URL.Query().Get("error"); e != "" {
		p.Error = e
	}
	p.Items = v
	s.render(w, r, "clients", p)
}

// clientDetail is the data of the page of one client.
type clientDetail struct {
	Client   *clients.Client
	Month    clients.Usage // the last 30 days
	Now      usageNow
	Sessions []clients.Session
}

// usageNow is the use of a client today and this month, with its limit
// and what is left. A field of Limit that is 0 is no limit.
type usageNow struct {
	Today        clients.Usage
	MonthBytes   int64 // in both directions, this calendar month
	Limit        clients.Limit
	SessionsLeft int
	TimeLeft     time.Duration
	BytesLeft    int64
}

// usage returns the use of a client today and this month. The day and
// the month are the same as for the limits of "dpbx -ppp".
//
//   - c: the client.
func (s *Server) usage(ctx context.Context, c *clients.Client) (usageNow, error) {
	now := time.Now()
	y, m, d := now.Date()
	u := usageNow{Limit: s.deps.Limits.For(c)}
	var err error
	if u.Today, err = s.deps.Clients.Usage(ctx, c.Name, time.Date(y, m, d, 0, 0, 0, 0, now.Location())); err != nil {
		return u, err
	}
	month, err := s.deps.Clients.Usage(ctx, c.Name, time.Date(y, m, 1, 0, 0, 0, 0, now.Location()))
	if err != nil {
		return u, err
	}
	u.MonthBytes = month.BytesIn + month.BytesOut
	u.SessionsLeft = max(u.Limit.SessionsDay-u.Today.Sessions, 0)
	u.TimeLeft = max(time.Duration(u.Limit.MinutesDay)*time.Minute-u.Today.Time, 0)
	u.BytesLeft = max(u.Limit.MBMonth*1_000_000-u.MonthBytes, 0)
	return u, nil
}

// clientPage shows one client with its usage of the last 30 days and
// its last 20 sessions.
func (s *Server) clientPage(w http.ResponseWriter, r *http.Request) {
	ctx, name := r.Context(), r.PathValue("name")
	c, err := s.deps.Clients.Get(ctx, name)
	if errors.Is(err, clients.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	p := page{Title: "Clients"}
	v := clientDetail{Client: c}
	if err == nil {
		v.Month, err = s.deps.Clients.Usage(ctx, c.Name, time.Now().AddDate(0, 0, -30))
	}
	if err == nil {
		v.Now, err = s.usage(ctx, c)
	}
	if err == nil {
		v.Sessions, err = s.deps.Clients.Sessions(ctx, c.Name, 20)
	}
	if err != nil {
		s.deps.Log.Error("web: client", "client", name, "err", err)
		p.Error = "The client directory is not available: " + err.Error()
	}
	p.Item = v
	s.render(w, r, "client", p)
}

// clientMatch tells if a client has q in its name or in a number. The
// case of the name does not matter.
func clientMatch(c clients.Client, q string) bool {
	if q == "" || strings.Contains(strings.ToLower(c.Name), strings.ToLower(q)) {
		return true
	}
	n := clients.Normalize(q)
	for _, num := range c.Numbers {
		if n != "" && strings.Contains(num, n) {
			return true
		}
	}
	return false
}

// clientLock locks or unlocks an account: "locked" is "1" or "0".
func (s *Server) clientLock(w http.ResponseWriter, r *http.Request) {
	name, locked := r.PathValue("name"), r.PostFormValue("locked") == "1"
	err := s.deps.Clients.SetLocked(r.Context(), name, locked)
	done := "unlocked"
	if locked {
		done = "locked"
	}
	if err == nil {
		s.deps.Log.Info("web: client account", "client", name, "locked", locked)
	}
	s.clientDone(w, r, done, err)
}

// clientNumber returns the handler that adds (add true) or removes the
// phone number in the form "number".
func (s *Server) clientNumber(add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, number := r.PathValue("name"), r.PostFormValue("number")
		var err error
		done := "removed"
		if add {
			err, done = s.deps.Clients.AddNumber(r.Context(), name, number), "added"
		} else {
			err = s.deps.Clients.RemoveNumber(r.Context(), name, number)
		}
		s.clientDone(w, r, done, err)
	}
}

// clientDone goes back to the clients page with a notice, or with the
// error.
func (s *Server) clientDone(w http.ResponseWriter, r *http.Request, done string, err error) {
	q := url.Values{"done": {done}}
	if err != nil {
		msg := err.Error()
		if errors.Is(err, clients.ErrNotFound) {
			msg = "There is no such client or number."
		}
		q = url.Values{"error": {msg}}
	}
	http.Redirect(w, r, "/clients?"+q.Encode(), http.StatusSeeOther)
}

// byteSize returns a number of bytes for people, for example "1.5 MB".
func byteSize(n int64) string {
	const unit = 1000
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	f, i := float64(n), 0
	for f >= unit && i < 4 {
		f /= unit
		i++
	}
	return strconv.FormatFloat(f, 'f', 1, 64) + " " + [...]string{"", "kB", "MB", "GB", "TB"}[i]
}

// duration returns a time in whole seconds, for example "1h2m3s".
func duration(d time.Duration) string { return d.Round(time.Second).String() }

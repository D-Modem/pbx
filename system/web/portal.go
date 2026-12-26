package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/D-Modem/pbx/service/clients"
	"github.com/D-Modem/pbx/service/payments"
)

// portalNotices are the notices of the portal.
var portalNotices = map[string]string{
	"removed": "The number is removed.",
}

// portalRoutes registers the client portal at /me, if the
// configuration opens it and the GUI has a client directory.
func (s *Server) portalRoutes() {
	if !s.cfg.Portal || s.deps.Clients == nil {
		return
	}
	s.mux.HandleFunc("GET /me/login", s.portalLoginPage)
	s.mux.HandleFunc("POST /me/login", s.portalLogin)
	s.mux.HandleFunc("POST /me/logout", s.portalAuth(s.portalLogout))
	s.mux.HandleFunc("GET /me", s.portalAuth(s.portalHome))
	s.mux.HandleFunc("POST /me/numbers/delete", s.portalAuth(s.portalNumber))
}

// clientKey is the context key of the client of a portal request.
type clientKey struct{}

// portalAuth lets a request through only with a valid client session,
// and only while the account can log in: a lock ends the access at the
// next request. A POST also needs the CSRF token of the session. The
// handler gets the client with portalClient.
func (s *Server) portalAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, session, ok := s.csess.user(r)
		if !ok {
			http.Redirect(w, r, "/me/login", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost && r.PostFormValue("csrf") != s.csess.csrf(session) {
			http.Error(w, "the form is not valid: load the page again", http.StatusForbidden)
			return
		}
		c, err := s.deps.Clients.Get(r.Context(), name)
		if err != nil || c.Locked || c.External {
			if err != nil && !errors.Is(err, clients.ErrNotFound) {
				s.deps.Log.Error("web: portal", "client", name, "err", err)
				http.Error(w, "the client directory is not available", http.StatusServiceUnavailable)
				return
			}
			s.csess.end(w)
			http.Redirect(w, r, "/me/login", http.StatusSeeOther)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), clientKey{}, c)))
	}
}

// portalClient returns the client of a request that portalAuth let
// through.
func portalClient(r *http.Request) *clients.Client {
	return r.Context().Value(clientKey{}).(*clients.Client)
}

// portalLoginPage shows the login form of the portal.
func (s *Server) portalLoginPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "portal-login", page{Title: "Log in", Portal: true})
}

// portalLogin checks the user name and the password of the BBS and
// starts a client session. Five failures from one address in 10 minutes
// ban it for one hour. The ban list is not the ban list of the
// administrator log-in.
func (s *Server) portalLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if s.cban.Banned(ip) {
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, r, "portal-login", page{Title: "Log in", Portal: true, Error: "Too many failed logins. Try again later."})
		return
	}
	c, err := s.deps.Clients.Check(r.Context(), r.PostFormValue("user"), r.PostFormValue("password"))
	if err != nil {
		msg := "The user name or the password is not correct."
		if errors.Is(err, clients.ErrLogin) {
			if s.cban.Fail(ip) {
				s.deps.Log.Warn("web: portal: banned after failed logins", "ip", ip)
			}
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			s.deps.Log.Error("web: portal", "err", err)
			msg = "The client directory is not available. Try again later."
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		s.render(w, r, "portal-login", page{Title: "Log in", Portal: true, Error: msg})
		return
	}
	s.cban.Success(ip)
	s.csess.start(w, r, c.Name)
	http.Redirect(w, r, "/me", http.StatusSeeOther)
}

// portalLogout ends the client session.
func (s *Server) portalLogout(w http.ResponseWriter, r *http.Request) {
	s.csess.end(w)
	http.Redirect(w, r, "/me/login", http.StatusSeeOther)
}

// portalView is the data of the portal page.
type portalView struct {
	Client   *clients.Client
	Now      usageNow
	Online   []clients.Online // the sessions of the client in progress
	Sessions []clients.Session
	Invoices []payments.Payment // the invoices that the client can pay
}

// portalHome shows the account of the client: the phone numbers, the
// use and the limits, the sessions in progress and the last sessions.
func (s *Server) portalHome(w http.ResponseWriter, r *http.Request) {
	ctx, c := r.Context(), portalClient(r)
	p := page{Title: "Your account", Portal: true, Notice: portalNotices[r.URL.Query().Get("done")], Error: r.URL.Query().Get("error")}
	v := portalView{Client: c, Invoices: s.openInvoices(c.Name)}
	var err error
	v.Now, err = s.usage(ctx, c)
	var online []clients.Online
	if err == nil {
		online, err = s.deps.Clients.ListOnline(ctx, clients.OnlineStale)
	}
	for _, o := range online {
		if o.Client == c.Name {
			v.Online = append(v.Online, o)
		}
	}
	if err == nil {
		v.Sessions, err = s.deps.Clients.Sessions(ctx, c.Name, 20)
	}
	if err != nil {
		s.deps.Log.Error("web: portal", "client", c.Name, "err", err)
		p.Error = "Some data is not available. Try again later."
	}
	p.Item = v
	s.render(w, r, "portal", p)
}

// portalNumber removes one of the phone numbers of the client. A client
// cannot add a number: a number of another person would let the client
// take the calls of that person, so only the sysop adds numbers.
func (s *Server) portalNumber(w http.ResponseWriter, r *http.Request) {
	c := portalClient(r)
	number := clients.Normalize(r.PostFormValue("number"))
	q := url.Values{"done": {"removed"}}
	found := false
	for _, n := range c.Numbers {
		found = found || n == number
	}
	switch {
	case !found:
		q = url.Values{"error": {"That number is not one of your numbers."}}
	default:
		if err := s.deps.Clients.RemoveNumber(r.Context(), c.Name, number); err != nil {
			s.deps.Log.Error("web: portal", "client", c.Name, "err", err)
			q = url.Values{"error": {"The number is not removed. Try again later."}}
		} else {
			s.deps.Log.Info("web: portal: number removed", "client", c.Name, "number", number)
		}
	}
	http.Redirect(w, r, "/me?"+q.Encode(), http.StatusSeeOther)
}

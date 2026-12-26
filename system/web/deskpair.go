package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/D-Modem/pbx/service/deskpair"
	"github.com/D-Modem/pbx/system/store"
)

// deskRoutes registers the desk pairs page and the endpoint of the desk
// agent, if the desk pairs are on, and connects the log-ins of the user
// portal to the pairs.
func (s *Server) deskRoutes() {
	if s.deps.DeskPairs == nil {
		return
	}
	s.mux.HandleFunc("GET /desk-pairs", s.auth(s.deskPage))
	s.mux.HandleFunc("POST /desk-pairs", s.auth(s.addDeskPair))
	s.mux.HandleFunc("POST /desk-pairs/delete", s.auth(s.deleteDeskPair))
	s.mux.HandleFunc("POST /desk-pairs/token", s.auth(s.deskToken))
	s.mux.HandleFunc("POST /desk/agent", s.deskAgent)
	s.psess.hook = s.deskPortal
}

// deskView is the data of the desk pairs page.
type deskView struct {
	Pairs    []deskpair.Status
	Computer string // the computer of a new token
	Token    string // a new token, shown once
	Server   string // the address of the GUI, for the agent command
}

// deskPage shows the pairs, their log-ins and the form to add a pair.
func (s *Server) deskPage(w http.ResponseWriter, r *http.Request) {
	s.renderDesk(w, r, "", "", nil)
}

// renderDesk shows the desk pairs page.
//
//   - computer, token: a new token to show once; empty for none.
//   - err: an error of the form; nil for none.
func (s *Server) renderDesk(w http.ResponseWriter, r *http.Request, computer, token string, err error) {
	p := page{Title: "Desk pairs", Notice: map[string]string{"delete": "The pair is removed."}[r.URL.Query().Get("done")],
		Item: deskView{Pairs: s.deps.DeskPairs.List(), Computer: computer, Token: token, Server: guiURL(r)}}
	if err != nil {
		p.Error = err.Error()
		w.WriteHeader(http.StatusBadRequest)
	}
	s.render(w, r, "desk-pairs", p)
}

// guiURL returns the address of the GUI that the browser used.
func guiURL(r *http.Request) string {
	u := url.URL{Scheme: "http", Host: r.Host}
	if r.TLS != nil {
		u.Scheme = "https"
	}
	return u.String()
}

// addDeskPair adds the pair of the form and shows its agent token once.
func (s *Server) addDeskPair(w http.ResponseWriter, r *http.Request) {
	p := deskpair.Pair{Computer: strings.TrimSpace(r.PostFormValue("computer")),
		Desk: strings.TrimSpace(r.PostFormValue("desk")), IP: strings.TrimSpace(r.PostFormValue("ip"))}
	token, err := s.deps.DeskPairs.Add(p)
	if err != nil {
		s.renderDesk(w, r, "", "", err)
		return
	}
	s.deps.Log.Info("web: desk pair added", "computer", p.Computer, "desk", p.Desk)
	s.renderDesk(w, r, p.Computer, token, nil)
}

// deskToken gives the pair of the form a new agent token and shows it
// once.
func (s *Server) deskToken(w http.ResponseWriter, r *http.Request) {
	computer := r.PostFormValue("computer")
	token, err := s.deps.DeskPairs.NewToken(computer)
	if err != nil {
		s.renderDesk(w, r, "", "", err)
		return
	}
	s.deps.Log.Info("web: desk pair token changed", "computer", computer)
	s.renderDesk(w, r, computer, token, nil)
}

// deleteDeskPair removes the pair of the form.
func (s *Server) deleteDeskPair(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.DeskPairs.Remove(r.PostFormValue("computer")); err != nil {
		s.renderDesk(w, r, "", "", err)
		return
	}
	http.Redirect(w, r, "/desk-pairs?done=delete", http.StatusSeeOther)
}

// deskAgent answers POST /desk/agent: an event of the desk agent, with
// the token of the pair as a bearer token and the body
// {"event": "login", "user": "ada"}. Five bad tokens from one address in
// 10 minutes ban the address for one hour.
func (s *Server) deskAgent(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if s.pban.Banned(ip) {
		jsonError(w, http.StatusTooManyRequests, errors.New("too many bad tokens"))
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	p, ok := s.deps.DeskPairs.ByToken(token)
	if !ok {
		if s.pban.Fail(ip) {
			s.deps.Log.Warn("web: desk agent: banned after bad tokens", "ip", ip)
		}
		jsonError(w, http.StatusUnauthorized, errors.New("the token is not correct"))
		return
	}
	s.pban.Success(ip)
	var body struct {
		Event string `json:"event"`
		User  string `json:"user"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		jsonError(w, http.StatusBadRequest, err)
		return
	}
	user, err := s.computerUser(r.Context(), body.User)
	if err != nil {
		s.deps.Log.Error("web: desk agent", "computer", p.Computer, "err", err)
		jsonError(w, http.StatusServiceUnavailable, errors.New("the database is not available"))
		return
	}
	if err := s.deps.DeskPairs.Agent(p, body.Event, user); err != nil {
		jsonError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]string{"desk": p.Desk, "user": user})
}

// computerUser returns the SIP user of the person that logged in at a
// computer, or "" if no extension matches. An extension matches with
// its number, its SIP user, its directory user, or the part of its
// directory user before "@". A Windows name "DOMAIN\ada" is "ada".
//
//   - name: the user name of the computer.
func (s *Server) computerUser(ctx context.Context, name string) (string, error) {
	if i := strings.LastIndexByte(name, '\\'); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		return "", nil
	}
	list, err := s.deps.Store.ListExtensions(ctx, s.deps.Tenant)
	if err != nil {
		return "", err
	}
	for _, e := range list {
		local, _, _ := strings.Cut(e.DirectoryUser, "@")
		if e.Enabled && (e.Number == name || e.SIPUser == name ||
			(e.DirectoryUser != "" && (strings.EqualFold(e.DirectoryUser, name) || strings.EqualFold(local, name)))) {
			return e.SIPUser, nil
		}
	}
	return "", nil
}

// deskPortal is the hook of the user portal sessions: a log-in or a
// log-out from a paired computer logs the desk in or out.
//
//   - r: the request of the log-in or the log-out.
//   - number: the extension number of the session.
//   - login: true for a log-in.
func (s *Server) deskPortal(r *http.Request, number string, login bool) {
	e, err := s.extension(r.Context(), number)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.deps.Log.Error("web: desk pair", "user", number, "err", err)
		}
		return
	}
	s.deps.DeskPairs.Web(clientIP(r), e.SIPUser, login)
}

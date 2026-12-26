package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/D-Modem/pbx/service/cdr"
	"github.com/D-Modem/pbx/system/store"
)

// agentNotices are the texts of the "done" values of the agent page.
var agentNotices = map[string]string{
	"in":     "You are logged in to the queue.",
	"out":    "You are logged out of the queue.",
	"paused": "You are paused in all your queues.",
	"ready":  "You are ready for calls.",
	"picked": "The caller rings your phone at the next try.",
}

// agentQueue is one queue on the agent page.
type agentQueue struct {
	Queue
	Member   *QueueMember // the user in the queue; nil if not a member
	CanLeave bool         // the user logged in and can log out
}

// agentView is the data of the agent page.
type agentView struct {
	Target string // the member of the user, for example "sip:201"
	Paused bool
	Queues []agentQueue
	// Today are the counts of the user today; nil with no call
	// records in the database.
	Today *cdr.Leader
}

// agentRoutes registers the agent page of the user portal, if D-PBX
// has queues.
func (s *Server) agentRoutes() {
	if s.deps.Queues == nil {
		return
	}
	s.mux.HandleFunc("GET /phone/queues", s.phoneAuth(s.agentPage))
	s.mux.HandleFunc("POST /phone/queues/{name}/agent", s.phoneAuth(s.agentLogin))
	s.mux.HandleFunc("POST /phone/queues/pause", s.phoneAuth(s.agentPause))
	s.mux.HandleFunc("POST /phone/queues/{name}/pick", s.phoneAuth(s.agentPick))
}

// agentTargets returns the queue member of an extension, as the agent
// feature code makes it ("sip:" and the SIP user), and the targets that
// can be the extension in the configuration.
func agentTargets(e store.Extension) (own string, all []string) {
	own = "sip:" + cmp.Or(e.SIPUser, e.Number)
	return own, []string{own, "sip:" + e.Number}
}

// agentPage shows the queues to the user: the waiting callers, the
// state of the user, the counts of the user today, and the buttons to
// log in or out, to pause, and to pick a caller. The page loads again
// every 5 seconds.
func (s *Server) agentPage(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	q := r.URL.Query()
	p := page{Title: "Queues", Phone: true, Refresh: 5, Notice: agentNotices[q.Get("done")], Error: q.Get("error")}
	own, targets := agentTargets(e)
	v := agentView{Target: own}
	for _, qu := range s.deps.Queues.Queues() {
		aq := agentQueue{Queue: qu}
		if i := slices.IndexFunc(qu.Members, func(m QueueMember) bool { return slices.Contains(targets, m.Target) }); i >= 0 {
			aq.Member = &qu.Members[i]
			aq.CanLeave = aq.Member.Agent
			v.Target = aq.Member.Target
			v.Paused = v.Paused || aq.Member.State == "paused"
		}
		v.Queues = append(v.Queues, aq)
	}
	if s.deps.History {
		v.Today = s.agentToday(r.Context(), targets)
	}
	p.Item = v
	s.render(w, r, "agent", p)
}

// agentToday returns the counts of the queue calls that one of the
// targets answered today, or nil.
func (s *Server) agentToday(ctx context.Context, targets []string) *cdr.Leader {
	now := time.Now()
	from, _ := cdr.Period("today", now)
	calls, err := s.deps.Store.QueueCalls(ctx, s.deps.Tenant, from, now.Add(time.Minute))
	if err != nil {
		s.deps.Log.Error("web: agent page", "err", err)
		return nil
	}
	in := cdr.BoardInput{Levels: map[string]time.Duration{}}
	for _, q := range s.deps.Queues.Queues() {
		if q.Seconds > 0 {
			in.Levels[q.Name] = time.Duration(q.Seconds) * time.Second
		}
	}
	for _, l := range cdr.Leaderboard(calls, in).Agents {
		if slices.Contains(targets, l.Member) {
			return &l
		}
	}
	return &cdr.Leader{}
}

// agentDone sends the user back to the agent page with a notice, or
// with an error.
func agentDone(w http.ResponseWriter, r *http.Request, done string, err error) {
	if err != nil {
		http.Redirect(w, r, "/phone/queues?error="+url.QueryEscape("No change: "+err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/phone/queues?done="+done, http.StatusSeeOther)
}

// agentLogin logs the user in to a queue or out of it, as the form
// "in" ("1" or "0") tells.
func (s *Server) agentLogin(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	own, _ := agentTargets(e)
	in := r.PostFormValue("in") == "1"
	err := s.deps.Queues.SetAgent(r.PathValue("name"), own, in)
	s.deps.Log.Info("web: user portal: queue agent", "user", e.Number, "queue", r.PathValue("name"), "in", in, "err", err)
	agentDone(w, r, map[bool]string{true: "in", false: "out"}[in], err)
}

// agentPause pauses the user in all queues, or ends the pause, as the
// form "paused" ("1" or "0") tells.
func (s *Server) agentPause(w http.ResponseWriter, r *http.Request) {
	paused := r.PostFormValue("paused") == "1"
	err := ownTarget(r)
	if err == nil {
		err = s.deps.Queues.SetPaused(r.PostFormValue("target"), paused)
	}
	agentDone(w, r, map[bool]string{true: "paused", false: "ready"}[paused], err)
}

// agentPick gives the waiting caller "id" of the queue to the user.
func (s *Server) agentPick(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	if err == nil {
		err = ownTarget(r)
	}
	if err == nil {
		err = s.deps.Queues.Pick(r.PathValue("name"), id, r.PostFormValue("target"))
	}
	agentDone(w, r, "picked", err)
}

// errNotYours tells that the form names the member of another user.
var errNotYours = errors.New("that is not your queue member")

// ownTarget returns errNotYours if the form field "target" is not a
// member of the user.
func ownTarget(r *http.Request) error {
	_, targets := agentTargets(phoneUser(r))
	if !slices.Contains(targets, r.PostFormValue("target")) {
		return errNotYours
	}
	return nil
}

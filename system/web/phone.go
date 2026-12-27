package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/service/phonectl"
	"github.com/D-Modem/pbx/system/store"
)

// phoneCookie is the session cookie of the user portal.
const phoneCookie = "dpbx_phone"

// maxForward is the longest forward number.
const maxForward = 32

// phoneNotices are the notices of the user portal, by the "done" value
// of the query.
var phoneNotices = map[string]string{
	"desk":     "The desk phone got the key.",
	"saved":    "Your settings are saved.",
	"dialing":  "Your phone rings now. Answer it to start the call.",
	"heard":    "The message is marked as heard.",
	"deleted":  "The message is deleted.",
	"pin":      "The PIN of the room is changed.",
	"locked":   "The room is locked: no new callers can come in.",
	"unlocked": "The room is open.",
	"muted":    "The caller is muted.",
	"unmuted":  "The caller can talk.",
	"kicked":   "The caller is removed from the room.",
	"notfound": "The caller is not in the room now.",
}

// phoneRoutes registers the user portal at /phone, if the configuration
// opens it.
func (s *Server) phoneRoutes() {
	if !s.cfg.UserPortal {
		return
	}
	s.mux.HandleFunc("GET /phone/login", s.phoneLoginPage)
	s.mux.HandleFunc("POST /phone/login", s.phoneLogin)
	s.mux.HandleFunc("POST /phone/logout", s.phoneAuth(s.phoneLogout))
	s.mux.HandleFunc("GET /phone", s.phoneAuth(s.phoneHome))
	s.mux.HandleFunc("POST /phone/features", s.phoneAuth(s.phoneFeatures))
	if s.deps.Dial != nil {
		s.mux.HandleFunc("GET /phone/dial", s.phoneAuth(s.phoneDialPage))
		s.mux.HandleFunc("POST /phone/dial", s.phoneAuth(s.phoneDial))
	}
	if s.deps.History {
		s.mux.HandleFunc("GET /phone/calls/{id}/recording", s.phoneAuth(func(w http.ResponseWriter, r *http.Request) {
			s.sendRecording(w, r, phoneUser(r).Number)
		}))
		if s.deps.Transcripts {
			s.mux.HandleFunc("GET /phone/calls/{id}/transcript", s.phoneAuth(func(w http.ResponseWriter, r *http.Request) {
				s.sendTranscript(w, r, phoneUser(r).Number)
			}))
		}
	}
	if s.deps.Voicemail != nil {
		s.mux.HandleFunc("GET /phone/voicemail/{id}/audio", s.phoneAuth(func(w http.ResponseWriter, r *http.Request) {
			s.sendMessageAudio(w, r, phoneUser(r).Number, r.PathValue("id"))
		}))
		s.mux.HandleFunc("POST /phone/voicemail/{id}/heard", s.phoneAuth(s.phoneMessage("heard")))
		s.mux.HandleFunc("POST /phone/voicemail/{id}/delete", s.phoneAuth(s.phoneMessage("deleted")))
	}
	if s.deps.Phones != nil {
		s.mux.HandleFunc("POST /phone/desk", s.phoneAuth(s.phoneDesk))
	}
	s.phoneRoomRoutes()
	s.teamRoutes()
	s.agentRoutes()
	s.meetRoutes()
	s.screenPopRoutes()
}

// phoneKey is the context key of the extension of a portal request.
type phoneKey struct{}

// phoneAuth lets a request through only with a valid session of an
// extension that is enabled and has a PIN: a change in the GUI ends the
// access at the next request. A POST also needs the CSRF token of the
// session. The handler gets the extension with phoneUser.
func (s *Server) phoneAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		number, session, ok := s.psess.user(r)
		if !ok {
			http.Redirect(w, r, "/phone/login", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost && formToken(r) != s.psess.csrf(session) {
			http.Error(w, "the form is not valid: load the page again", http.StatusForbidden)
			return
		}
		e, err := s.extension(r.Context(), number)
		if err != nil || !canLogIn(e) {
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				s.deps.Log.Error("web: user portal", "user", number, "err", err)
				http.Error(w, "the database is not available", http.StatusServiceUnavailable)
				return
			}
			s.psess.end(w)
			http.Redirect(w, r, "/phone/login", http.StatusSeeOther)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), phoneKey{}, e)))
	}
}

// phoneUser returns the extension of a request that phoneAuth let
// through.
func phoneUser(r *http.Request) store.Extension {
	return r.Context().Value(phoneKey{}).(store.Extension)
}

// canLogIn tells if an extension can log in to the user portal: it is
// enabled and has a PIN or a time-based PIN.
func canLogIn(e store.Extension) bool { return e.Enabled && (e.PIN != "" || e.TOTP != "") }

// extension returns the extension of a number.
//
// It returns store.ErrNotFound if no extension has the number.
func (s *Server) extension(ctx context.Context, number string) (store.Extension, error) {
	list, err := s.deps.Store.ListExtensions(ctx, s.deps.Tenant)
	if err != nil {
		return store.Extension{}, err
	}
	for _, e := range list {
		if e.Number == number {
			return e, nil
		}
	}
	return store.Extension{}, store.ErrNotFound
}

// phoneLoginPage shows the log-in form of the user portal.
func (s *Server) phoneLoginPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "phone-login", page{Title: "Log in", Phone: true, SSO: s.ssoLabel(true)})
}

// phoneLogin checks the extension number and its PIN, and starts a
// session. The PIN check is the check of the phone (package pin): one
// lockout for the phone and the web. Five failures from one address in
// 10 minutes also ban the address for one hour.
func (s *Server) phoneLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		s.render(w, r, "phone-login", page{Title: "Log in", Phone: true, SSO: s.ssoLabel(true), Error: msg})
	}
	if s.pban.Banned(ip) {
		fail(http.StatusTooManyRequests, "Too many failed logins. Try again later.")
		return
	}
	number := strings.TrimSpace(r.PostFormValue("user"))
	e, err := s.extension(r.Context(), number)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.deps.Log.Error("web: user portal", "err", err)
		fail(http.StatusServiceUnavailable, "The database is not available. Try again later.")
		return
	}
	creds := module.Credentials{PIN: e.PIN, TOTP: e.TOTP}
	if err != nil || !canLogIn(e) || !s.pins.Check(number, creds, r.PostFormValue("pin"), time.Now()) {
		if s.pban.Fail(ip) {
			s.deps.Log.Warn("web: user portal: banned after failed logins", "ip", ip)
		}
		fail(http.StatusUnauthorized, "The extension or the PIN is not correct.")
		return
	}
	s.pban.Success(ip)
	s.deps.Log.Info("web: user portal log-in", "user", e.Number, "ip", ip)
	s.loggedIn(w, r, s.phone, s.psess, "/phone", e.Number)
}

// phoneLogout ends the session.
func (s *Server) phoneLogout(w http.ResponseWriter, r *http.Request) {
	s.psess.logout(w, r)
	http.Redirect(w, r, "/phone/login", http.StatusSeeOther)
}

// phoneView is the data of the user portal page.
type phoneView struct {
	Ext       store.Extension
	Settings  bool // the portal can change Features
	Features  module.UserFeatures
	Voicemail bool // the user has a voicemail box
	Messages  []module.VoicemailMessage
	History   bool // the portal shows the calls
	Dial      bool // the portal has click to call
	Team      bool // the portal has the team page
	Pop       bool // the portal has the screen pop page
	Queues    bool // the portal has the agent page
	Meet      bool // the portal has the meeting page
	Desk      bool // the portal controls the desk phone
	Calls     []store.CallRow
	Poor      float64
	Rooms     []OwnedRoom // the conference rooms of the user
	TopUp     *topUpView  // the top-up of the prepaid account; nil for none
}

// phoneHome shows the settings, the voicemail and the last 20 calls of
// the user.
func (s *Server) phoneHome(w http.ResponseWriter, r *http.Request) {
	ctx, e := r.Context(), phoneUser(r)
	q := r.URL.Query()
	p := page{Title: "Your phone", Phone: true, Notice: phoneNotices[q.Get("done")], Error: q.Get("error")}
	v := phoneView{Ext: e, Poor: metrics.PoorMOS, History: s.deps.History, Dial: s.deps.Dial != nil, Team: s.deps.Team != nil, Pop: s.deps.Lines != nil, Queues: s.deps.Queues != nil,
		Meet: s.deps.Meet != nil && s.cfg.Meet.WebSocket != "", Desk: s.deps.Phones != nil}
	var errs []error
	if v.Settings = s.deps.Features != nil; v.Settings {
		f, err := s.deps.Features.UserFeatures(ctx, e.Number)
		errs = append(errs, err)
		v.Features = f
	}
	if vm := s.deps.Voicemail; vm != nil && vm.HasMailbox(e.Number) {
		msgs, err := vm.Messages(e.Number)
		errs = append(errs, err)
		v.Voicemail, v.Messages = true, msgs
	}
	if c := s.deps.Conferences; c != nil {
		v.Rooms = c.Owned(e.Number)
	}
	v.TopUp = s.topUpOf(e.Number)
	if v.History {
		calls, err := s.deps.Store.ListCalls(ctx, s.deps.Tenant, store.CallFilter{User: e.Number, Limit: 20, Transcripts: s.deps.Transcripts})
		errs = append(errs, err)
		v.Calls = calls
	}
	if err := errors.Join(errs...); err != nil {
		s.deps.Log.Error("web: user portal", "user", e.Number, "err", err)
		p.Error = "A part of the page is not available: " + err.Error()
	}
	p.Item = v
	s.render(w, r, "phone", p)
}

// deskUser returns the SIP user of the desk phone of an extension: the
// hot desk where a desk pair logged the user in, else the own phone.
func (s *Server) deskUser(e store.Extension) string {
	if s.deps.DeskPairs != nil {
		if desk, ok := s.deps.DeskPairs.DeskOf(e.Number); ok {
			return desk
		}
	}
	return cmp.Or(e.SIPUser, e.Number)
}

// phoneDesk presses a key of the "do" field on the desk phone of the
// user: answer, hold, resume or hangup.
func (s *Server) phoneDesk(w http.ResponseWriter, r *http.Request) {
	e, action := phoneUser(r), r.PostFormValue("do")
	if !slices.Contains(phonectl.Actions, action) {
		http.Error(w, "no such action", http.StatusBadRequest)
		return
	}
	if err := s.deps.Phones.Do(r.Context(), s.deskUser(e), action); err != nil {
		s.deps.Log.Info("web: desk phone", "user", e.Number, "action", action, "err", err)
		http.Redirect(w, r, "/phone?error="+url.QueryEscape("The desk phone did not do it: "+err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/phone?done=desk", http.StatusSeeOther)
}

// phoneFeatures saves do not disturb and the forward numbers of the
// form.
func (s *Server) phoneFeatures(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	if s.deps.Features == nil {
		http.NotFound(w, r)
		return
	}
	// The form changes some settings; the others, for example the
	// speed dial and the block list, stay.
	f, err := s.deps.Features.UserFeatures(r.Context(), e.Number)
	if err != nil {
		s.deps.Log.Error("web: user portal features", "user", e.Number, "err", err)
		http.Redirect(w, r, "/phone?error="+url.QueryEscape("The settings are not saved: "+err.Error()), http.StatusSeeOther)
		return
	}
	f.DND = r.PostFormValue("dnd") == "1"
	f.ForwardAll = strings.TrimSpace(r.PostFormValue("forward_all"))
	f.ForwardBusy = strings.TrimSpace(r.PostFormValue("forward_busy"))
	f.ForwardNoAnswer = strings.TrimSpace(r.PostFormValue("forward_noanswer"))
	f.RejectAnonymous = r.PostFormValue("reject_anonymous") == "1"
	f.CallWaitingOff = r.PostFormValue("call_waiting") != "1"
	f.FollowMeOff = r.PostFormValue("followme") != "1"
	f.HideCallerID = r.PostFormValue("hide_callerid") == "1"
	for _, n := range []string{f.ForwardAll, f.ForwardBusy, f.ForwardNoAnswer} {
		if !validForward(n) {
			http.Redirect(w, r, "/phone?error="+url.QueryEscape("A forward number can have only digits, +, * and #, at most 32."), http.StatusSeeOther)
			return
		}
	}
	if err := s.deps.Features.SetUserFeatures(r.Context(), e.Number, f); err != nil {
		s.deps.Log.Error("web: user portal features", "user", e.Number, "err", err)
		http.Redirect(w, r, "/phone?error="+url.QueryEscape("The settings are not saved: "+err.Error()), http.StatusSeeOther)
		return
	}
	s.deps.Log.Info("web: user portal features", "user", e.Number, "dnd", f.DND, "all", f.ForwardAll, "busy", f.ForwardBusy, "noanswer", f.ForwardNoAnswer)
	http.Redirect(w, r, "/phone?done=saved", http.StatusSeeOther)
}

// validForward tells if a forward number has only the keys of a phone.
// An empty number is valid: no forward.
func validForward(n string) bool {
	return len(n) <= maxForward && strings.Trim(n, "0123456789+*#") == ""
}

// phoneMessage returns the handler that marks a message of the user's
// box as heard or deletes it.
//
//   - done: "heard" or "deleted".
func (s *Server) phoneMessage(done string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		box := phoneUser(r).Number
		http.Redirect(w, r, "/phone"+s.changeMessage(box, box, r.PathValue("id"), done), http.StatusSeeOther)
	}
}

// dialNumber tells if a number is valid for click to call: 1 to 32
// characters of digits, "+", "*" and "#", after the removal of spaces,
// dots, dashes and parentheses.
func dialNumber(v string) (string, bool) {
	n := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r == '+', r == '*', r == '#':
			return r
		case r == ' ', r == '-', r == '.', r == '(', r == ')':
			return -1
		}
		return 'x'
	}, v)
	return n, n != "" && len(n) <= 32 && !strings.Contains(n, "x")
}

// phoneDialPage shows the click to call page: the number and a button.
// A CRM links to it, for example "/phone/dial?number=+15551234567". The
// call starts only with the button (POST), so that a link alone cannot
// start a call.
func (s *Server) phoneDialPage(w http.ResponseWriter, r *http.Request) {
	n, ok := dialNumber(r.URL.Query().Get("number"))
	p := page{Title: "Call a number", Phone: true}
	if !ok && r.URL.Query().Get("number") != "" {
		p.Error = "The number is not valid."
	}
	if !ok {
		n = ""
	}
	p.Item = n
	s.render(w, r, "phone-dial", p)
}

// phoneDial starts a click to call: the phone of the user rings, and
// when it answers, D-PBX calls the number.
func (s *Server) phoneDial(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	n, ok := dialNumber(r.PostFormValue("number"))
	if !ok {
		http.Redirect(w, r, "/phone/dial?number="+url.QueryEscape(r.PostFormValue("number")), http.StatusSeeOther)
		return
	}
	// The phone rings for up to 30 seconds: do not hold the page.
	go func() {
		if err := s.deps.Dial(e.Number, n); err != nil {
			s.deps.Log.Info("web: click to call", "user", e.Number, "number", n, "err", err)
		}
	}()
	http.Redirect(w, r, "/phone?done=dialing", http.StatusSeeOther)
}

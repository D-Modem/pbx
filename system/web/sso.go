package web

import (
	"html/template"
	"net/http"
	"strings"

	"github.com/D-Modem/pbx/system/scim"
	"github.com/D-Modem/pbx/system/sso"
	"github.com/D-Modem/pbx/system/store"
)

// The purposes of a single sign-on log-in.
const (
	ssoAdmin = "admin" // the administrator GUI
	ssoPhone = "phone" // the user portal
)

// ssoRoutes registers single sign-on and SCIM, if they are configured.
func (s *Server) ssoRoutes() {
	if s.sso != nil {
		s.mux.HandleFunc("GET /login/sso", s.ssoBegin(ssoAdmin))
		if s.sso.Portal() {
			s.mux.HandleFunc("GET /phone/login/sso", s.ssoBegin(ssoPhone))
		}
		s.mux.HandleFunc("GET "+sso.CallbackPath, s.ssoCallback)
	}
	if s.scim != nil {
		s.mux.Handle(scim.Prefix+"/", s.scim)
	}
}

// ssoLabel returns the text of the single sign-on button of a log-in
// page, or "" for no button.
//
//   - phone: the page is the log-in of the user portal.
func (s *Server) ssoLabel(phone bool) string {
	if s.sso == nil || (phone && !s.sso.Portal()) {
		return ""
	}
	return s.sso.Label()
}

// ssoBegin returns the handler that sends the browser to the identity
// provider.
func (s *Server) ssoBegin(purpose string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.sso.Begin(w, r, purpose); err != nil {
			s.deps.Log.Error("web: single sign-on", "err", err)
			s.ssoFail(w, r, purpose, http.StatusBadGateway, "The identity provider is not available. Try again later.")
		}
	}
}

// ssoFail shows the log-in page of a purpose with an error.
func (s *Server) ssoFail(w http.ResponseWriter, r *http.Request, purpose string, code int, msg string) {
	w.WriteHeader(code)
	if purpose == ssoPhone {
		s.render(w, r, "phone-login", page{Title: "Log in", Phone: true, Error: msg, SSO: s.ssoLabel(true)})
		return
	}
	s.render(w, r, "login", page{Title: "Log in", Error: msg, SSO: s.ssoLabel(false)})
}

// ssoCallback completes a log-in and starts the session of its
// purpose.
func (s *Server) ssoCallback(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	id, purpose, err := s.sso.Complete(w, r)
	if err != nil {
		s.deps.Log.Warn("web: single sign-on", "ip", ip, "err", err)
		s.ssoFail(w, r, purpose, http.StatusUnauthorized, "The single sign-on did not complete. Try again.")
		return
	}
	switch purpose {
	case ssoAdmin:
		if !s.sso.Admin(id) {
			s.deps.Log.Warn("web: single sign-on: not an administrator", "user", id.User, "ip", ip)
			s.ssoFail(w, r, purpose, http.StatusForbidden, "You are not an administrator of D-PBX.")
			return
		}
		s.sess.start(w, r, id.User)
		s.deps.Log.Info("web: single sign-on log-in", "user", id.User, "ip", ip)
		ssoRedirect(w, "/")
	case ssoPhone:
		e, err := s.directoryExtension(r, id)
		if err != nil {
			s.deps.Log.Warn("web: user portal: single sign-on", "user", id.User, "ip", ip, "err", err)
			s.ssoFail(w, r, purpose, http.StatusForbidden, "No extension is for your user.")
			return
		}
		s.psess.start(w, r, e.Number)
		s.deps.Log.Info("web: user portal single sign-on log-in", "user", e.Number, "directory_user", id.User, "ip", ip)
		ssoRedirect(w, "/phone")
	}
}

// directoryExtension returns the enabled extension whose directory
// user is the user or the email of an identity.
func (s *Server) directoryExtension(r *http.Request, id sso.Identity) (store.Extension, error) {
	list, err := s.deps.Store.ListExtensions(r.Context(), s.deps.Tenant)
	if err != nil {
		return store.Extension{}, err
	}
	for _, e := range list {
		if e.Enabled && e.DirectoryUser != "" &&
			(strings.EqualFold(e.DirectoryUser, id.User) || strings.EqualFold(e.DirectoryUser, id.Email)) {
			return e, nil
		}
	}
	return store.Extension{}, store.ErrNotFound
}

// ssoRedirectPage goes on to the GUI from the page itself. A 303 to the
// GUI is a part of the redirects that the identity provider started,
// so the browser does not send the SameSite=Strict session cookie with
// it.
var ssoRedirectPage = template.Must(template.New("").Parse(
	`<!DOCTYPE html><meta http-equiv="refresh" content="0;url={{.}}"><title>D-PBX</title><a href="{{.}}">Continue</a>`))

// ssoRedirect writes ssoRedirectPage for a path of the GUI.
func ssoRedirect(w http.ResponseWriter, path string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = ssoRedirectPage.Execute(w, path)
}

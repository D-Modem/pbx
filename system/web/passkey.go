package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/D-Modem/pbx/system/store"
)

// PasskeyConfig turns on passkeys (WebAuthn) in the web GUI and the
// user portal. A user adds passkeys on the Passkeys page, and then logs
// in with a passkey in place of the password or PIN. With
// SecondFactor, a user with a passkey must also use it after the
// password or PIN.
type PasskeyConfig struct {
	// RPID is the DNS name of the GUI, for example "pbx.example.com".
	// A passkey works only on this name and its subdomains.
	RPID string `json:"rp_id"`
	// Origins are the addresses of the GUI in the browser, for example
	// "https://pbx.example.com:8443". Default: "https://" + RPID.
	Origins []string `json:"origins"`
	// SecondFactor makes a user with a passkey use it after the
	// password or PIN.
	SecondFactor bool `json:"second_factor"`
}

// ceremonyTime is how long a browser has to answer a passkey request.
const ceremonyTime = 5 * time.Minute

// ceremonyCookie holds the ID of the passkey request of a browser.
const ceremonyCookie = "dpbx_webauthn"

// passkeyRealm is one group of users that log in with passkeys: the
// administrators, or the users of the user portal. Each has its own
// paths, sessions and owners, with the same code.
type passkeyRealm struct {
	base    string    // the path prefix: "" or "/phone"
	owner   string    // the prefix of the owners: "admin:" or "ext:"
	sess    *sessions // the session after the log-in
	pending *sessions // the password or PIN is correct; the passkey step is next
	login   string    // the template of the log-in page
	phone   bool      // the pages are of the user portal
	// wrap lets a request through with a session of the realm.
	wrap func(http.HandlerFunc) http.HandlerFunc
	// current returns the user of a request that wrap let through.
	current func(*http.Request) string
	// valid tells if a user can still log in, for example an
	// extension that is enabled.
	valid func(ctx context.Context, user string) bool
}

// passkeyUser is a user with its passkeys, for package webauthn.
type passkeyUser struct {
	owner string
	creds []webauthn.Credential
	ids   map[string]int64 // the credential ID (base64url) to the store id
}

func (u *passkeyUser) WebAuthnID() []byte                         { return []byte(u.owner) }
func (u *passkeyUser) WebAuthnName() string                       { return u.name() }
func (u *passkeyUser) WebAuthnDisplayName() string                { return u.name() }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// name returns the user name with no owner prefix.
func (u *passkeyUser) name() string {
	_, n, _ := strings.Cut(u.owner, ":")
	return n
}

// ceremony is a passkey request that waits for the answer of the
// browser.
type ceremony struct {
	data    webauthn.SessionData
	owner   string // the user that asked; empty for a log-in with no user name
	expires time.Time
}

// ceremonies keeps the passkey requests in memory. Each is good for one
// answer, until ceremonyTime ends.
type ceremonies struct {
	mu sync.Mutex
	m  map[string]ceremony
}

// put keeps a request and sets the cookie with its ID.
func (c *ceremonies) put(w http.ResponseWriter, secure bool, cer ceremony) {
	id := rand.Text()
	now := time.Now()
	cer.expires = now.Add(ceremonyTime)
	c.mu.Lock()
	for k, v := range c.m {
		if now.After(v.expires) {
			delete(c.m, k)
		}
	}
	c.m[id] = cer
	c.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: ceremonyCookie, Value: id, Path: "/", HttpOnly: true, Secure: secure,
		SameSite: http.SameSiteStrictMode, MaxAge: int(ceremonyTime / time.Second)})
}

// take removes the request of the cookie and returns it. It returns
// false if there is none, or if its time ended.
func (c *ceremonies) take(r *http.Request) (ceremony, bool) {
	ck, err := r.Cookie(ceremonyCookie)
	if err != nil {
		return ceremony{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cer, ok := c.m[ck.Value]
	delete(c.m, ck.Value)
	return cer, ok && time.Now().Before(cer.expires)
}

// newPasskeys checks the passkey configuration and makes the realms.
// It does nothing if passkeys are off.
func (s *Server) newPasskeys() error {
	pc := s.cfg.Passkeys
	if pc == nil {
		return nil
	}
	if pc.RPID == "" {
		return errors.New("web: passkeys need rp_id, the DNS name of the GUI")
	}
	origins := pc.Origins
	if len(origins) == 0 {
		origins = []string{"https://" + pc.RPID}
	}
	wa, err := webauthn.New(&webauthn.Config{RPID: pc.RPID, RPDisplayName: "D-PBX", RPOrigins: origins})
	if err != nil {
		return fmt.Errorf("web: passkeys: %w", err)
	}
	s.wa, s.ceremonies = wa, &ceremonies{m: map[string]ceremony{}}
	s.admin = &passkeyRealm{
		owner: "admin:", sess: s.sess, pending: pendingSessions(s.cfg.Secure, "/"), login: "login",
		wrap: s.auth,
		current: func(r *http.Request) string {
			u, _, _ := s.sess.user(r)
			return u
		},
		// A directory user that the directory removed cannot get a new
		// session with the password, but its passkeys stay: remove
		// them on the Passkeys page of an administrator.
		valid: func(context.Context, string) bool { return true },
	}
	if s.cfg.UserPortal {
		s.phone = &passkeyRealm{
			base: "/phone", owner: "ext:", sess: s.psess, pending: pendingSessions(s.cfg.Secure, "/phone"),
			login: "phone-login", phone: true, wrap: s.phoneAuth,
			current: func(r *http.Request) string { return phoneUser(r).Number },
			valid: func(ctx context.Context, number string) bool {
				e, err := s.extension(ctx, number)
				return err == nil && canLogIn(e)
			},
		}
	}
	return nil
}

// pendingSessions returns the sessions of the passkey step after the
// password: a short time, and a cookie of their own.
func pendingSessions(secure bool, path string) *sessions {
	p := newSessions(secure, "dpbx_second", path)
	p.ttl = ceremonyTime
	return p
}

// passkeyRoutes adds the passkey pages of each realm.
func (s *Server) passkeyRoutes() {
	for _, rl := range []*passkeyRealm{s.admin, s.phone} {
		if rl == nil {
			continue
		}
		b := rl.base
		s.mux.HandleFunc("GET "+b+"/passkeys", rl.wrap(s.passkeysPage(rl)))
		s.mux.HandleFunc("POST "+b+"/passkeys/new/begin", rl.wrap(s.passkeyAddBegin(rl)))
		s.mux.HandleFunc("POST "+b+"/passkeys/new/finish", rl.wrap(s.passkeyAddFinish(rl)))
		s.mux.HandleFunc("POST "+b+"/passkeys/{id}/delete", rl.wrap(s.passkeyDelete(rl)))
		s.mux.HandleFunc("POST "+b+"/login/passkey/begin", s.passkeyLoginBegin(rl))
		s.mux.HandleFunc("POST "+b+"/login/passkey/finish", s.passkeyLoginFinish(rl))
		s.mux.HandleFunc("GET "+b+"/login/second", s.secondPage(rl))
		s.mux.HandleFunc("POST "+b+"/login/second/begin", s.secondBegin(rl))
		s.mux.HandleFunc("POST "+b+"/login/second/finish", s.secondFinish(rl))
	}
}

// loggedIn starts the session of a user after a correct password or
// PIN. With SecondFactor and a passkey, the passkey step comes first.
//
//   - rl: the realm; nil if passkeys are off.
//   - sess, home: the session and the home page, for no realm.
//   - user: the user name or the extension number.
func (s *Server) loggedIn(w http.ResponseWriter, r *http.Request, rl *passkeyRealm, sess *sessions, home, user string) {
	if rl != nil && s.cfg.Passkeys.SecondFactor {
		if u, err := s.passkeyUser(r.Context(), rl.owner+user); err == nil && len(u.creds) > 0 {
			rl.pending.start(w, r, user)
			http.Redirect(w, r, rl.base+"/login/second", http.StatusSeeOther)
			return
		}
	}
	sess.start(w, r, user)
	http.Redirect(w, r, home, http.StatusSeeOther)
}

// passkeyUser reads the passkeys of an owner.
func (s *Server) passkeyUser(ctx context.Context, owner string) (*passkeyUser, error) {
	list, err := s.deps.Store.ListPasskeys(ctx, s.deps.Tenant, owner)
	if err != nil {
		return nil, err
	}
	u := &passkeyUser{owner: owner, ids: make(map[string]int64, len(list))}
	for _, p := range list {
		var c webauthn.Credential
		if err := json.Unmarshal([]byte(p.Data), &c); err != nil {
			return nil, fmt.Errorf("passkey %d: %w", p.ID, err)
		}
		u.creds = append(u.creds, c)
		u.ids[p.CredentialID] = p.ID
	}
	return u, nil
}

// passkeyView is the data of the Passkeys page.
type passkeyView struct {
	Base string // the path prefix of the realm
	List []store.Passkey
}

// passkeysPage shows the passkeys of the user, with the forms to add
// and remove them.
func (s *Server) passkeysPage(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := s.deps.Store.ListPasskeys(r.Context(), s.deps.Tenant, rl.owner+rl.current(r))
		p := page{Title: "Passkeys", Phone: rl.phone, Item: passkeyView{Base: rl.base, List: list}}
		if err != nil {
			p.Error = err.Error()
		}
		if r.URL.Query().Get("added") != "" {
			p.Notice = "The passkey is added."
		}
		s.render(w, r, "passkeys", p)
	}
}

// passkeyAddBegin starts the registration of a new passkey of the user.
// The passkey is a discoverable credential, so that the user can log in
// with no user name.
func (s *Server) passkeyAddBegin(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := s.passkeyUser(r.Context(), rl.owner+rl.current(r))
		if err != nil {
			jsonError(w, http.StatusServiceUnavailable, err)
			return
		}
		exclude := make([]protocol.CredentialDescriptor, len(u.creds))
		for i := range u.creds {
			exclude[i] = u.creds[i].Descriptor()
		}
		opts, data, err := s.wa.BeginRegistration(u, webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
			webauthn.WithExclusions(exclude))
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err)
			return
		}
		s.ceremonies.put(w, s.cfg.Secure, ceremony{data: *data, owner: u.owner})
		writeJSON(w, opts)
	}
}

// passkeyAddFinish checks the answer of the browser and keeps the new
// passkey. The query parameter "name" names it.
func (s *Server) passkeyAddFinish(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		owner := rl.owner + rl.current(r)
		cer, ok := s.ceremonies.take(r)
		if !ok || cer.owner != owner {
			jsonError(w, http.StatusBadRequest, errors.New("the request expired: try again"))
			return
		}
		u, err := s.passkeyUser(r.Context(), owner)
		if err != nil {
			jsonError(w, http.StatusServiceUnavailable, err)
			return
		}
		cred, err := s.wa.FinishRegistration(u, cer.data, r)
		if err != nil {
			jsonError(w, http.StatusBadRequest, fmt.Errorf("the passkey is not valid: %w", err))
			return
		}
		data, _ := json.Marshal(cred)
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			name = "Passkey"
		}
		if len(name) > 64 {
			name = name[:64]
		}
		p := store.Passkey{Owner: owner, CredentialID: base64.RawURLEncoding.EncodeToString(cred.ID), Name: name, Data: string(data)}
		if _, err := s.deps.Store.AddPasskey(r.Context(), s.deps.Tenant, p); err != nil {
			jsonError(w, http.StatusServiceUnavailable, err)
			return
		}
		s.deps.Log.Info("web: passkey added", "owner", owner, "name", name)
		writeJSON(w, map[string]string{"redirect": rl.base + "/passkeys?added=1"})
	}
}

// passkeyDelete removes a passkey of the user.
func (s *Server) passkeyDelete(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err == nil {
			err = s.deps.Store.DeletePasskey(r.Context(), s.deps.Tenant, rl.owner+rl.current(r), id)
		}
		if err != nil {
			http.Error(w, "no such passkey", http.StatusNotFound)
			return
		}
		http.Redirect(w, r, rl.base+"/passkeys", http.StatusSeeOther)
	}
}

// passkeyLoginBegin starts a log-in with a passkey and no user name: the
// browser shows the passkeys of the site.
func (s *Server) passkeyLoginBegin(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		opts, data, err := s.wa.BeginDiscoverableLogin()
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err)
			return
		}
		s.ceremonies.put(w, s.cfg.Secure, ceremony{data: *data})
		writeJSON(w, opts)
	}
}

// passkeyLoginFinish checks the answer of the browser and starts the
// session of the owner of the passkey. A passkey is a full log-in: it
// needs no password or PIN. Failures count in the ban list of the
// address, as wrong passwords do.
func (s *Server) passkeyLoginFinish(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		ban := s.ban
		if rl.phone {
			ban = s.pban
		}
		if ban.Banned(ip) {
			jsonError(w, http.StatusTooManyRequests, errors.New("too many failed logins: try again later"))
			return
		}
		cer, ok := s.ceremonies.take(r)
		if !ok {
			jsonError(w, http.StatusBadRequest, errors.New("the request expired: try again"))
			return
		}
		var found *passkeyUser
		handler := func(rawID, userHandle []byte) (webauthn.User, error) {
			p, err := s.deps.Store.PasskeyByCredential(r.Context(), s.deps.Tenant, base64.RawURLEncoding.EncodeToString(rawID))
			if err != nil || p.Owner != string(userHandle) || !strings.HasPrefix(p.Owner, rl.owner) {
				return nil, errors.New("no such passkey")
			}
			found, err = s.passkeyUser(r.Context(), p.Owner)
			return found, err
		}
		_, cred, err := s.wa.FinishPasskeyLogin(handler, cer.data, r)
		if err == nil && !rl.valid(r.Context(), found.name()) {
			err = errors.New("the user cannot log in")
		}
		if err != nil {
			if ban.Fail(ip) {
				s.deps.Log.Warn("web: banned after failed logins", "ip", ip)
			}
			s.deps.Log.Info("web: passkey log-in failed", "ip", ip, "err", err)
			jsonError(w, http.StatusUnauthorized, errors.New("the passkey is not correct"))
			return
		}
		ban.Success(ip)
		s.usedPasskey(r.Context(), found, cred)
		rl.sess.start(w, r, found.name())
		s.deps.Log.Info("web: passkey log-in", "user", found.name(), "ip", ip)
		writeJSON(w, map[string]string{"redirect": rl.home()})
	}
}

// home returns the home page of the realm.
func (rl *passkeyRealm) home() string {
	if rl.base == "" {
		return "/"
	}
	return rl.base
}

// usedPasskey writes the new signature counter of a passkey after a
// log-in. A failure is only logged: the log-in is good.
func (s *Server) usedPasskey(ctx context.Context, u *passkeyUser, cred *webauthn.Credential) {
	id, ok := u.ids[base64.RawURLEncoding.EncodeToString(cred.ID)]
	if !ok {
		return
	}
	data, _ := json.Marshal(cred)
	if err := s.deps.Store.UsePasskey(ctx, s.deps.Tenant, id, string(data)); err != nil {
		s.deps.Log.Warn("web: passkey update", "err", err)
	}
	if cred.Authenticator.CloneWarning {
		s.deps.Log.Warn("web: the signature counter of a passkey went back: a copy of the passkey can exist", "owner", u.owner)
	}
}

// secondPage shows the passkey step after a correct password or PIN.
func (s *Server) secondPage(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := rl.pending.user(r); !ok {
			http.Redirect(w, r, rl.base+"/login", http.StatusSeeOther)
			return
		}
		s.render(w, r, "passkey-second", page{Title: "Log in", Phone: rl.phone, Item: passkeyView{Base: rl.base}})
	}
}

// secondBegin asks the browser for a passkey of the user of the
// password step.
func (s *Server) secondBegin(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, _, ok := rl.pending.user(r)
		if !ok {
			jsonError(w, http.StatusUnauthorized, errors.New("log in again"))
			return
		}
		u, err := s.passkeyUser(r.Context(), rl.owner+user)
		if err != nil {
			jsonError(w, http.StatusServiceUnavailable, err)
			return
		}
		opts, data, err := s.wa.BeginLogin(u)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}
		s.ceremonies.put(w, s.cfg.Secure, ceremony{data: *data, owner: u.owner})
		writeJSON(w, opts)
	}
}

// secondFinish checks the passkey of the second step and starts the
// session.
func (s *Server) secondFinish(rl *passkeyRealm) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, _, ok := rl.pending.user(r)
		cer, okc := s.ceremonies.take(r)
		if !ok || !okc || cer.owner != rl.owner+user {
			jsonError(w, http.StatusUnauthorized, errors.New("log in again"))
			return
		}
		u, err := s.passkeyUser(r.Context(), cer.owner)
		if err != nil {
			jsonError(w, http.StatusServiceUnavailable, err)
			return
		}
		cred, err := s.wa.FinishLogin(u, cer.data, r)
		if err != nil {
			s.deps.Log.Info("web: passkey step failed", "user", user, "err", err)
			jsonError(w, http.StatusUnauthorized, errors.New("the passkey is not correct"))
			return
		}
		s.usedPasskey(r.Context(), u, cred)
		rl.pending.end(w)
		rl.sess.start(w, r, user)
		writeJSON(w, map[string]string{"redirect": rl.home()})
	}
}

// writeJSON sends v as JSON.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// jsonError sends an error as JSON: {"error": "..."}.
func jsonError(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

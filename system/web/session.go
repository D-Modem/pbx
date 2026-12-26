package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The names of the session cookies.
const (
	sessionCookie = "dpbx_session" // the administrator
	clientCookie  = "dpbx_client"  // a client in the portal
)

// sessionTime is how long a session is valid after the login.
const sessionTime = 12 * time.Hour

// sessions signs and checks session cookies. A cookie holds the user
// name, the end time and an HMAC of both. The server keeps no session
// state, and the key changes when D-PBX starts, so all sessions end at a
// restart.
//
// The administrator and the clients have different sessions, each with
// its own key and cookie, so that a cookie of one is never valid for
// the other.
type sessions struct {
	key    []byte
	cookie string        // the cookie name
	path   string        // the cookie path
	secure bool          // set the Secure flag (the GUI is behind HTTPS)
	ttl    time.Duration // how long a session is valid
	now    func() time.Time
	// hook is told of each log-in and log-out; nil for none. The user
	// portal uses it for the desk pairs (deskpair.go).
	hook func(r *http.Request, user string, login bool)
}

// newSessions returns sessions with a random key.
//
//   - secure: set the Secure flag on the cookie.
//   - cookie, path: the cookie name and path.
func newSessions(secure bool, cookie, path string) *sessions {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return &sessions{key: key, cookie: cookie, path: path, secure: secure, ttl: sessionTime, now: time.Now}
}

// mac returns the HMAC of the parts, joined by "|".
func (s *sessions) mac(parts ...string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(strings.Join(parts, "|")))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// start sets a new session cookie for a user.
//
//   - w, r: the response and the request of the log-in.
//   - user: the user of the session.
func (s *sessions) start(w http.ResponseWriter, r *http.Request, user string) {
	if s.hook != nil {
		s.hook(r, user, true)
	}
	end := strconv.FormatInt(s.now().Add(s.ttl).Unix(), 10)
	value := base64.RawURLEncoding.EncodeToString([]byte(user)) + "." + end
	http.SetCookie(w, &http.Cookie{
		Name: s.cookie, Value: value + "." + s.mac("session", value),
		Path: s.path, HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
		MaxAge: int(s.ttl / time.Second),
	})
}

// logout tells the hook of the log-out of the user of the request, and
// removes the session cookie.
func (s *sessions) logout(w http.ResponseWriter, r *http.Request) {
	if user, _, ok := s.user(r); ok && s.hook != nil {
		s.hook(r, user, false)
	}
	s.end(w)
}

// end removes the session cookie.
func (s *sessions) end(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: s.cookie, Value: "", Path: s.path, MaxAge: -1,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode})
}

// user returns the user of a valid session, and the session value for
// the CSRF token.
func (s *sessions) user(r *http.Request) (user, session string, ok bool) {
	c, err := r.Cookie(s.cookie)
	if err != nil {
		return "", "", false
	}
	value, sig, found := strings.Cut(c.Value, ".")
	if !found {
		return "", "", false
	}
	end, sig, found := strings.Cut(sig, ".")
	if !found {
		return "", "", false
	}
	value += "." + end
	if !hmac.Equal([]byte(sig), []byte(s.mac("session", value))) {
		return "", "", false
	}
	t, err := strconv.ParseInt(end, 10, 64)
	if err != nil || s.now().Unix() > t {
		return "", "", false
	}
	name, err := base64.RawURLEncoding.DecodeString(strings.SplitN(value, ".", 2)[0])
	if err != nil {
		return "", "", false
	}
	return string(name), value, true
}

// csrf returns the CSRF token of a session: an HMAC of the session, so
// that a page of another site cannot know it.
func (s *sessions) csrf(session string) string { return s.mac("csrf", session) }

// formToken returns the CSRF token of a POST: the X-CSRF-Token header
// of a script request with a JSON body, or else the csrf form field.
func formToken(r *http.Request) string {
	if t := r.Header.Get("X-CSRF-Token"); t != "" {
		return t
	}
	return r.PostFormValue("csrf")
}

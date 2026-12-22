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

// sessionCookie is the name of the session cookie.
const sessionCookie = "dpbx_session"

// sessionTime is how long a session is valid after the login.
const sessionTime = 12 * time.Hour

// sessions signs and checks session cookies. A cookie holds the user
// name, the end time and an HMAC of both. The server keeps no session
// state, and the key changes when D-PBX starts, so all sessions end at a
// restart.
type sessions struct {
	key    []byte
	secure bool // set the Secure flag (the GUI is behind HTTPS)
	now    func() time.Time
}

// newSessions returns sessions with a random key.
//
//   - secure: set the Secure flag on the cookie.
func newSessions(secure bool) *sessions {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return &sessions{key: key, secure: secure, now: time.Now}
}

// mac returns the HMAC of the parts, joined by "|".
func (s *sessions) mac(parts ...string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(strings.Join(parts, "|")))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// start sets a new session cookie for a user.
func (s *sessions) start(w http.ResponseWriter, user string) {
	end := strconv.FormatInt(s.now().Add(sessionTime).Unix(), 10)
	value := base64.RawURLEncoding.EncodeToString([]byte(user)) + "." + end
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value + "." + s.mac("session", value),
		Path: "/", HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
		MaxAge: int(sessionTime / time.Second),
	})
}

// end removes the session cookie.
func (s *sessions) end(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode})
}

// user returns the user of a valid session, and the session value for
// the CSRF token.
func (s *sessions) user(r *http.Request) (user, session string, ok bool) {
	c, err := r.Cookie(sessionCookie)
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

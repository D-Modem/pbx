package ppp

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"strconv"
	"time"
)

// The codes of PAP (RFC 1334) and CHAP (RFC 1994).
const (
	papRequest = 1
	papAck     = 2
	papNak     = 3

	chapChallenge = 1
	chapResponse  = 2
	chapSuccess   = 3
	chapFailure   = 4
)

// authTimeout is the time that the peer has to authenticate.
const authTimeout = 30 * time.Second

// authenticator runs PAP or CHAP-MD5 after LCP opens: on a server it
// checks the peer, on a client it sends the account.
type authenticator struct {
	l        *Link
	proto    string // AuthPAP or AuthCHAP
	server   bool
	id       byte
	value    []byte    // the last CHAP challenge
	deadline time.Time // the end of the authentication time
	resend   time.Time // when the client sends its request again, or the server its challenge
	done     bool
}

// newAuthenticator makes the authentication of a link.
//
//   - proto: AuthPAP or AuthCHAP.
//   - server: true checks the peer; false sends the account.
func newAuthenticator(l *Link, proto string, server bool) *authenticator {
	return &authenticator{l: l, proto: proto, server: server}
}

// protocol returns the PPP protocol number of the authentication.
func (a *authenticator) protocol() uint16 {
	if a.proto == AuthPAP {
		return ProtoPAP
	}
	return ProtoCHAP
}

// start begins the authentication: a server sends a CHAP challenge, a
// client sends its PAP request.
func (a *authenticator) start(now time.Time) {
	a.deadline = now.Add(authTimeout)
	a.send(now)
}

// send sends the packet that starts the exchange, if this side starts
// it, and sets the time to send it again.
func (a *authenticator) send(now time.Time) {
	switch {
	case a.server && a.proto == AuthCHAP:
		a.id++
		a.value = make([]byte, 16)
		rand.Read(a.value)
		data := append([]byte{byte(len(a.value))}, a.value...)
		data = append(data, a.l.cfg.Name...)
		a.l.sendControl(ProtoCHAP, control{code: chapChallenge, id: a.id, data: data})
	case !a.server && a.proto == AuthPAP:
		a.id++
		user, pw := a.l.cfg.User, a.l.cfg.Password
		data := append([]byte{byte(len(user))}, user...)
		data = append(append(data, byte(len(pw))), pw...)
		a.l.sendControl(ProtoPAP, control{code: papRequest, id: a.id, data: data})
	default:
		return // the peer starts
	}
	a.resend = now.Add(a.l.cfg.restart)
}

// tick sends the first packet again, and ends the link after the
// authentication time.
func (a *authenticator) tick(now time.Time) {
	if a.done {
		return
	}
	if now.After(a.deadline) {
		a.fail("the authentication took too long")
		return
	}
	if !a.resend.IsZero() && now.After(a.resend) {
		a.send(now)
	}
}

// fail ends the link after a failed authentication.
func (a *authenticator) fail(reason string) {
	a.done = true
	a.l.authFailed(reason)
}

// succeed lets the link go on to IPCP.
//
//   - user: the user that the server accepted; empty on a client.
func (a *authenticator) succeed(user string) {
	a.done = true
	a.l.authOK(user)
}

// input handles a PAP or CHAP packet.
func (a *authenticator) input(c control) {
	if a.done {
		// A server answers a repeated PAP request again, because its
		// Ack can be lost (RFC 1334 section 2.2.1).
		if a.server && a.proto == AuthPAP && c.code == papRequest && a.l.user != "" {
			a.l.sendControl(ProtoPAP, control{code: papAck, id: c.id, data: []byte{0}})
		}
		return
	}
	switch {
	case a.server && a.proto == AuthPAP && c.code == papRequest:
		user, pw, ok := splitPAP(c.data)
		if ok && a.checkPassword(user, pw) {
			a.l.sendControl(ProtoPAP, control{code: papAck, id: c.id, data: []byte{0}})
			a.succeed(user)
			return
		}
		msg := "authentication failed"
		a.l.sendControl(ProtoPAP, control{code: papNak, id: c.id, data: append([]byte{byte(len(msg))}, msg...)})
		a.fail("PAP: bad user name or password for " + quote(user))
	case a.server && a.proto == AuthCHAP && c.code == chapResponse && c.id == a.id:
		value, name, ok := splitCHAP(c.data)
		if ok && a.checkCHAP(c.id, name, value) {
			a.l.sendControl(ProtoCHAP, control{code: chapSuccess, id: c.id})
			a.succeed(name)
			return
		}
		a.l.sendControl(ProtoCHAP, control{code: chapFailure, id: c.id})
		a.fail("CHAP: bad response for " + quote(name))
	case !a.server && a.proto == AuthPAP && c.id == a.id:
		switch c.code {
		case papAck:
			a.succeed("")
		case papNak:
			a.fail("PAP: the server refused the account")
		}
	case !a.server && a.proto == AuthCHAP:
		switch c.code {
		case chapChallenge:
			challenge, _, ok := splitCHAP(c.data)
			if !ok {
				return
			}
			h := md5.New()
			h.Write([]byte{c.id})
			h.Write([]byte(a.l.cfg.Password))
			h.Write(challenge)
			data := append([]byte{md5.Size}, h.Sum(nil)...)
			data = append(data, a.l.cfg.User...)
			a.l.sendControl(ProtoCHAP, control{code: chapResponse, id: c.id, data: data})
		case chapSuccess:
			a.succeed("")
		case chapFailure:
			a.fail("CHAP: the server refused the account")
		}
	}
}

// checkPassword compares a PAP password with the secret of the user,
// or asks Config.Check if Secret does not know the user.
func (a *authenticator) checkPassword(user, pw string) bool {
	secret, ok := a.secret(user)
	if !ok {
		return user != "" && a.l.cfg.Check != nil && a.l.cfg.Check(user, pw)
	}
	return subtle.ConstantTimeCompare([]byte(secret), []byte(pw)) == 1
}

// checkCHAP checks a CHAP-MD5 response.
func (a *authenticator) checkCHAP(id byte, user string, value []byte) bool {
	secret, ok := a.secret(user)
	if !ok {
		return false
	}
	h := md5.New()
	h.Write([]byte{id})
	h.Write([]byte(secret))
	h.Write(a.value)
	return subtle.ConstantTimeCompare(h.Sum(nil), value) == 1
}

// secret returns the secret of a user from the configuration.
func (a *authenticator) secret(user string) (string, bool) {
	if a.l.cfg.Secret == nil || user == "" {
		return "", false
	}
	return a.l.cfg.Secret(user)
}

// splitPAP returns the peer ID and the password of a PAP request.
func splitPAP(b []byte) (user, pw string, ok bool) {
	if len(b) < 1 || len(b) < 1+int(b[0])+1 {
		return "", "", false
	}
	user, b = string(b[1:1+b[0]]), b[1+b[0]:]
	if len(b) < 1+int(b[0]) {
		return "", "", false
	}
	return user, string(b[1 : 1+b[0]]), true
}

// splitCHAP returns the value and the name of a CHAP challenge or
// response.
func splitCHAP(b []byte) (value []byte, name string, ok bool) {
	if len(b) < 1 || len(b) < 1+int(b[0]) {
		return nil, "", false
	}
	return b[1 : 1+b[0]], string(b[1+b[0]:]), true
}

// quote returns a user name for the log, quoted and with a limit on
// its length.
func quote(s string) string {
	if len(s) > 64 {
		s = s[:64]
	}
	return strconv.Quote(s)
}

package sip

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"time"

	"github.com/icholy/digest"
)

// nonceLife is how long a digest nonce is good for.
const nonceLife = 5 * time.Minute

// auth makes and checks SIP digest challenges (RFC 3261 section 22,
// RFC 2617). The nonces have no server state: each nonce holds its
// time and an HMAC of the time and the source address. So a nonce is
// good only from the address that got it, and only for nonceLife.
type auth struct {
	realm string
	key   [32]byte // the HMAC key; new at each start
	users func(user string) (password string, ok bool)
	// pass checks a one-time password of a user for an INVITE, with
	// the function that checks the response for a password. nil: none.
	pass func(user string, match func(password string) bool) bool
	now  func() time.Time
}

// newAuth makes an auth with a random key.
//
//   - realm: the digest realm, for example "dpbx".
//   - users: gives the password of a user.
func newAuth(realm string, users func(string) (string, bool)) *auth {
	a := &auth{realm: realm, users: users, now: time.Now}
	rand.Read(a.key[:])
	return a
}

// sign returns the HMAC of a time and a source address.
func (a *auth) sign(t uint64, src string) []byte {
	m := hmac.New(sha256.New, a.key[:])
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], t)
	m.Write(b[:])
	m.Write([]byte(src))
	return m.Sum(nil)[:16]
}

// challenge returns the value of a WWW-Authenticate or
// Proxy-Authenticate header.
//
//   - src: the IP address of the client, without the port.
//   - stale: true if the client used a nonce that is too old.
func (a *auth) challenge(src string, stale bool) string {
	t := uint64(a.now().Unix())
	var raw [24]byte
	binary.BigEndian.PutUint64(raw[:8], t)
	copy(raw[8:], a.sign(t, src))
	c := digest.Challenge{
		Realm:     a.realm,
		Nonce:     base64.RawURLEncoding.EncodeToString(raw[:]),
		Algorithm: "MD5", // the only algorithm that older ATAs know
		QOP:       []string{"auth"},
		Stale:     stale,
	}
	return c.String()
}

// Results of check.
type authResult int

const (
	authOK    authResult = iota
	authBad              // wrong user, password or nonce: count as a failure
	authStale            // a good response with an old nonce: challenge again
)

// check checks the value of an Authorization or Proxy-Authorization
// header and returns the user name.
//
//   - header: the header value.
//   - method: the SIP method of the request.
//   - src: the IP address of the client, without the port.
//   - tenant: the tenant of the domain of the request; "" for none.
//     The user name that check returns is "user@tenant".
func (a *auth) check(header, method, src, tenant string) (string, authResult) {
	cred, err := digest.ParseCredentials(header)
	if err != nil || cred.Realm != a.realm {
		return "", authBad
	}
	name := qualify(cred.Username, tenant) // the user inside D-PBX
	raw, err := base64.RawURLEncoding.DecodeString(cred.Nonce)
	if err != nil || len(raw) != 24 {
		return name, authBad
	}
	t := binary.BigEndian.Uint64(raw[:8])
	if !hmac.Equal(raw[8:], a.sign(t, src)) {
		return name, authBad
	}
	// match makes the expected response from the same parameters.
	chal := digest.Challenge{Realm: a.realm, Nonce: cred.Nonce, Algorithm: cred.Algorithm}
	if cred.QOP != "" {
		chal.QOP = []string{cred.QOP}
	}
	match := func(password string) bool {
		want, err := digest.Digest(&chal, digest.Options{
			Method: method, URI: cred.URI, Username: cred.Username, Password: password,
			Count: cred.Nc, Cnonce: cred.Cnonce,
		})
		return err == nil && subtle.ConstantTimeCompare([]byte(want.Response), []byte(cred.Response)) == 1
	}
	password, ok := a.users(name)
	if !ok {
		return name, authBad
	}
	if !match(password) && (method != "INVITE" || a.pass == nil || !a.pass(name, match)) {
		return name, authBad
	}
	if age := a.now().Unix() - int64(t); age < 0 || age > int64(nonceLife/time.Second) {
		return name, authStale
	}
	return name, authOK
}

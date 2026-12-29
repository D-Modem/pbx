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
	authOK        authResult = iota
	authBad                  // wrong user or password for a D-PBX nonce: count as a failure
	authStale                // a good response with a nonce that is old or not ours: challenge again, stale=true
	authChallenge            // no usable credential for D-PBX: challenge again, no failure
)

// check checks the value of an Authorization or Proxy-Authorization
// header and returns the user name.
//
// Only a wrong response to a nonce that D-PBX gave to this address is
// authBad. A credential for another realm, an empty nonce or a nonce
// that D-PBX did not make is not an attempt to guess a password: the
// client gets a new challenge (RFC 3261 section 22.4). Some phones,
// for example the Grandstream DP752, send such a credential in their
// first REGISTER. A restart of D-PBX also makes all old nonces bad.
//
//   - header: the header value.
//   - method: the SIP method of the request.
//   - src: the IP address of the client, without the port.
//   - tenant: the tenant of the domain of the request; "" for none.
//     The user name that check returns is "user@tenant".
func (a *auth) check(header, method, src, tenant string) (string, authResult) {
	cred, err := digest.ParseCredentials(header)
	if err != nil || cred.Realm != a.realm || cred.Nonce == "" {
		return "", authChallenge
	}
	name := qualify(cred.Username, tenant) // the user inside D-PBX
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
	password, known := a.users(name)
	issued, ok := a.issued(cred.Nonce, src)
	if !ok {
		// Not our nonce. A correct response tells the client to use
		// the new nonce with the same password; any other response
		// gets a plain challenge. Neither counts as a failure.
		if known && match(password) {
			return name, authStale
		}
		return name, authChallenge
	}
	if !known {
		return name, authBad
	}
	if !match(password) && (method != "INVITE" || a.pass == nil || !a.pass(name, match)) {
		return name, authBad
	}
	if age := a.now().Unix() - int64(issued); age < 0 || age > int64(nonceLife/time.Second) {
		return name, authStale
	}
	return name, authOK
}

// issued checks that D-PBX made a nonce for a source address. It
// returns the time of the nonce, and false if the nonce is not ours:
// bad encoding, another address or a key from before a restart.
//
//   - nonce: the nonce of the credential.
//   - src: the IP address of the client, without the port.
func (a *auth) issued(nonce, src string) (uint64, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil || len(raw) != 24 {
		return 0, false
	}
	t := binary.BigEndian.Uint64(raw[:8])
	return t, hmac.Equal(raw[8:], a.sign(t, src))
}

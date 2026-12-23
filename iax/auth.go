package iax

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// NewChallenge returns a random challenge for MD5 authentication.
func NewChallenge() string {
	b := make([]byte, 8)
	rand.Read(b)
	return strconv.FormatUint(binary.BigEndian.Uint64(b), 10)
}

// MD5Result returns the answer to a challenge: the MD5 digest of the
// challenge and the secret, in lower-case hex (RFC 5456 section 8.6.16).
func MD5Result(challenge, secret string) string {
	sum := md5.Sum([]byte(challenge + secret))
	return hex.EncodeToString(sum[:])
}

// CheckMD5 tells if an answer to a challenge is correct. It takes the
// same time for each wrong answer.
func CheckMD5(challenge, secret, answer string) bool {
	want := MD5Result(challenge, secret)
	return subtle.ConstantTimeCompare([]byte(want), []byte(strings.ToLower(answer))) == 1
}

// Tokens makes and checks call tokens. A call token proves that the
// sender of a NEW or REGREQ gets packets at its source address, before
// D-PBX keeps state for it. Asterisk sends and asks for them.
type Tokens struct {
	key [32]byte
	now func() time.Time
}

// TokenLife is the time that a call token stays valid.
const TokenLife = 10 * time.Second

// NewTokens makes a token source with a random key.
func NewTokens() *Tokens {
	t := &Tokens{now: time.Now}
	rand.Read(t.key[:])
	return t
}

// Make returns a token for an address: "<unix time>?<MAC>".
func (t *Tokens) Make(addr netip.AddrPort) string {
	ts := strconv.FormatInt(t.now().Unix(), 10)
	return ts + "?" + t.mac(ts, addr)
}

// Check tells if a token is valid for an address.
func (t *Tokens) Check(token string, addr netip.AddrPort) bool {
	ts, mac, ok := strings.Cut(token, "?")
	if !ok {
		return false
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	age := t.now().Sub(time.Unix(sec, 0))
	if age < -time.Second || age > TokenLife {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(t.mac(ts, addr)))
}

// mac returns the MAC of a time and an address, in hex.
func (t *Tokens) mac(ts string, addr netip.AddrPort) string {
	h := hmac.New(sha256.New, t.key[:])
	h.Write([]byte(ts))
	h.Write([]byte(addr.String()))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Package otp makes and checks time-based one-time PINs (TOTP, RFC
// 6238), as authenticator apps show them. A caller keys the PIN on the
// phone keypad, so a PIN has only digits.
package otp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The parameters of the PINs. Authenticator apps use these values by
// default, so D-PBX does not change them.
const (
	Digits    = 6                // the length of a PIN
	Step      = 30 * time.Second // a new PIN each step
	SecretLen = 20               // the bytes of a new secret (160 bits, as RFC 4226 recommends)
)

// ErrSecret tells that a secret is not valid base32.
var ErrSecret = errors.New("otp: the secret is not base32")

// b32 is the encoding of secrets: base32 with no padding.
var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a new random secret in base32, for an
// authenticator app.
func NewSecret() string {
	b := make([]byte, SecretLen)
	rand.Read(b) // never fails (crypto/rand)
	return b32.EncodeToString(b)
}

// ParseSecret decodes a base32 secret. It ignores spaces, dashes,
// padding and case, because apps show secrets in groups.
//
//   - s: the secret, for example "JBSW Y3DP EHPK 3PXP".
func ParseSecret(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '=':
			return -1
		}
		return r
	}, strings.ToUpper(s))
	b, err := b32.DecodeString(s)
	if err != nil || len(b) == 0 {
		return nil, ErrSecret
	}
	return b, nil
}

// HOTP returns the PIN for one counter value (RFC 4226 section 5.3).
//
//   - key: the secret.
//   - counter: the counter; TOTP uses the step number.
//   - digits: the length of the PIN, 6 to 8.
func HOTP(key []byte, counter uint64, digits int) string {
	mac := hmac.New(sha1.New, key) // RFC 4226 and the authenticator apps use HMAC-SHA1
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	// Dynamic truncation: 31 bits from the offset in the last nibble.
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, v%mod)
}

// StepAt returns the step number of a time.
func StepAt(t time.Time) int64 { return t.Unix() / int64(Step/time.Second) }

// TOTP returns the PIN at a time, with Digits digits.
//
//   - key: the secret.
//   - t: the time.
func TOTP(key []byte, t time.Time) string { return HOTP(key, uint64(StepAt(t)), Digits) }

// URI returns the otpauth URI of a secret. An authenticator app reads
// it from a QR code or from a link.
//
//   - issuer: the name of the system, for example "D-PBX".
//   - account: the user, for example "201".
//   - secret: the secret in base32.
func URI(issuer, account, secret string) string {
	v := url.Values{"secret": {secret}, "issuer": {issuer}}
	label := url.PathEscape(issuer + ":" + account)
	return "otpauth://totp/" + label + "?" + v.Encode()
}

// Verifier checks PINs. It accepts a PIN of the step before and the
// step after the current step, for a clock that is not exact. It
// accepts each step of a user only once, so that a PIN that someone
// heard or saw cannot be used again. It is safe for concurrent use.
// Its zero value is ready to use.
type Verifier struct {
	mu   sync.Mutex
	last map[string]int64 // the user to the last step that it used
}

// Verify tells if a PIN is correct for a user now.
//
//   - user: the key for the replay check, for example "201".
//   - key: the secret of the user.
//   - pin: the digits that the caller keyed.
//   - now: the current time.
func (v *Verifier) Verify(user string, key []byte, pin string, now time.Time) bool {
	if len(pin) != Digits {
		return false
	}
	step := StepAt(now)
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, s := range [...]int64{step, step - 1, step + 1} {
		if s <= v.last[user] {
			continue // used already, or older than a used step
		}
		if subtle.ConstantTimeCompare([]byte(HOTP(key, uint64(s), Digits)), []byte(pin)) == 1 {
			if v.last == nil {
				v.last = make(map[string]int64)
			}
			v.last[user] = s
			return true
		}
	}
	return false
}

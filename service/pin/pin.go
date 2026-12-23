// Package pin checks the PINs that callers key to log in: a fixed PIN,
// a time-based PIN (package otp), or both. app.auth and voicemail use
// it, so that one user has one replay check and one lockout.
package pin

import (
	"crypto/subtle"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/otp"
)

// The lockout: after MaxFailures failed entries for one user in
// Window, all entries for the user fail for LockTime. The lockout
// stops a caller who tries all PINs.
const (
	MaxFailures = 5
	Window      = 15 * time.Minute
	LockTime    = 15 * time.Minute
)

// Checker checks entries and keeps the replay check and the lockout.
// It is safe for concurrent use. Its zero value is ready to use.
type Checker struct {
	verifier otp.Verifier

	mu       sync.Mutex
	failures map[string][]time.Time // the user to the times of recent failures
	locked   map[string]time.Time   // the user to the end of its lockout
}

// Default is the checker of the process.
var Default Checker

// Check tells if an entry logs a user in.
//
//   - user: the number of the user.
//   - c: the credentials of the user. With PIN and TOTP, the entry is
//     the PIN and then the time-based PIN. With no credentials, no
//     entry is correct.
//   - entry: the digits that the caller keyed.
//   - now: the current time.
func (k *Checker) Check(user string, c module.Credentials, entry string, now time.Time) bool {
	if k.isLocked(user, now) {
		return false
	}
	ok := k.match(user, c, entry, now)
	if !ok {
		k.fail(user, now)
	}
	return ok
}

// match compares an entry with the credentials.
func (k *Checker) match(user string, c module.Credentials, entry string, now time.Time) bool {
	fixed := entry
	if c.TOTP != "" {
		if len(entry) < otp.Digits {
			return false
		}
		fixed, entry = entry[:len(entry)-otp.Digits], entry[len(entry)-otp.Digits:]
	}
	if c.PIN == "" && c.TOTP == "" {
		return false
	}
	// Compare the fixed PIN first and always, so that the time does not
	// tell which part was wrong.
	pinOK := subtle.ConstantTimeCompare([]byte(fixed), []byte(c.PIN)) == 1
	if c.TOTP == "" {
		return pinOK
	}
	key, err := otp.ParseSecret(c.TOTP)
	if err != nil || !pinOK {
		return false
	}
	return k.verifier.Verify(user, key, entry, now)
}

// isLocked tells if a user is locked out now.
func (k *Checker) isLocked(user string, now time.Time) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	end, ok := k.locked[user]
	if ok && now.After(end) {
		delete(k.locked, user)
		return false
	}
	return ok
}

// fail records a failed entry, and locks the user out after
// MaxFailures in Window.
func (k *Checker) fail(user string, now time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.failures == nil {
		k.failures = make(map[string][]time.Time)
		k.locked = make(map[string]time.Time)
	}
	recent := k.failures[user][:0]
	for _, t := range k.failures[user] {
		if now.Sub(t) < Window {
			recent = append(recent, t)
		}
	}
	recent = append(recent, now)
	if len(recent) >= MaxFailures {
		k.locked[user] = now.Add(LockTime)
		recent = nil
	}
	if len(recent) == 0 {
		delete(k.failures, user)
	} else {
		k.failures[user] = recent
	}
}

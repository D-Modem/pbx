package sip

import (
	"crypto/rand"
	"time"
)

// passLife is how long a one-time password of the meeting page is good
// for. The page asks for the password when the user clicks Join.
const passLife = time.Minute

// meetPass is a one-time password of a user.
type meetPass struct {
	password string
	expires  time.Time
}

// MeetPass makes a one-time SIP password for a user of the user portal,
// for the meeting page (web.Meet). The password is good for one INVITE
// in passLife. A new password replaces the last one of the user.
//
//   - user: the SIP user name, "user@tenant" for a tenant.
func (c *Channel) MeetPass(user string) string {
	password := rand.Text()
	c.passes.Store(user, &meetPass{password: password, expires: time.Now().Add(passLife)})
	return password
}

// usePass checks the response of an INVITE against the one-time password
// of a user, and removes the password when it matches (auth.pass).
//
//   - user: the SIP user name.
//   - match: tells if the response is for a password.
func (c *Channel) usePass(user string, match func(password string) bool) bool {
	v, ok := c.passes.Load(user)
	if !ok {
		return false
	}
	p := v.(*meetPass)
	if time.Now().After(p.expires) {
		c.passes.CompareAndDelete(user, v)
		return false
	}
	return match(p.password) && c.passes.CompareAndDelete(user, v)
}

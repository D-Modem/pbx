package sip

import (
	"testing"
	"time"

	"github.com/icholy/digest"
)

// respond makes the Authorization value that a client sends for a
// challenge.
func respond(t *testing.T, chal, user, password string) string {
	t.Helper()
	c, err := digest.ParseChallenge(chal)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := digest.Digest(c, digest.Options{Method: "INVITE", URI: "sip:600@pbx", Username: user, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	return cred.String()
}

func TestAuth(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	a := newAuth("dpbx", func(u string) (string, bool) { return "secret", u == "201" })
	a.now = func() time.Time { return now }

	chal := a.challenge("192.0.2.1", false)
	tests := []struct {
		name, user, password, src string
		age                       time.Duration
		want                      authResult
	}{
		{"good", "201", "secret", "192.0.2.1", 0, authOK},
		{"wrong password", "201", "nope", "192.0.2.1", 0, authBad},
		{"unknown user", "202", "secret", "192.0.2.1", 0, authBad},
		{"good response, nonce from another address", "201", "secret", "192.0.2.2", 0, authStale},
		{"wrong password, nonce from another address", "201", "nope", "192.0.2.2", 0, authChallenge},
		{"old nonce", "201", "secret", "192.0.2.1", nonceLife + time.Second, authStale},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a.now = func() time.Time { return now.Add(tc.age) }
			_, got := a.check(respond(t, chal, tc.user, tc.password), "INVITE", tc.src, "")
			if got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

// dp752Authorization is the Authorization header of the first REGISTER
// of a Grandstream DP752 (firmware 1.0.21.33): the realm is the server
// address, and the nonce and response are empty.
const dp752Authorization = `Digest username="3002", realm="172.16.4.10", nonce="", uri="sip:172.16.4.10", response=""`

// TestAuthNoUsableCredential checks that credentials that D-PBX did not
// ask for get a new challenge and do not count as failures.
func TestAuthNoUsableCredential(t *testing.T) {
	a := newAuth("dpbx", func(u string) (string, bool) { return "secret", u == "3002" })
	tests := []struct{ name, header string }{
		{"DP752 first REGISTER", dp752Authorization},
		{"empty nonce in our realm", `Digest username="3002", realm="dpbx", nonce="", uri="sip:pbx", response=""`},
		{"another realm", `Digest username="3002", realm="other", nonce="abc", uri="sip:pbx", response="0123"`},
		{"nonce that is not ours", `Digest username="3002", realm="dpbx", nonce="abc", uri="sip:pbx", response="0123"`},
		{"not a digest", `Basic MzAwMjpzZWNyZXQ=`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, got := a.check(tc.header, "REGISTER", "172.16.4.60", ""); got != authChallenge {
				t.Fatalf("got %d, want %d (authChallenge)", got, authChallenge)
			}
		})
	}
}

// TestAuthAfterRestart checks that a nonce from before a restart (an
// old key) gets stale=true for the right password, and a new
// challenge with no failure for a wrong password.
func TestAuthAfterRestart(t *testing.T) {
	users := func(u string) (string, bool) { return "secret", u == "201" }
	chal := newAuth("dpbx", users).challenge("192.0.2.1", false)
	a := newAuth("dpbx", users) // the new key after the restart
	if _, got := a.check(respond(t, chal, "201", "secret"), "INVITE", "192.0.2.1", ""); got != authStale {
		t.Fatalf("right password: got %d, want %d (authStale)", got, authStale)
	}
	if _, got := a.check(respond(t, chal, "201", "nope"), "INVITE", "192.0.2.1", ""); got != authChallenge {
		t.Fatalf("wrong password: got %d, want %d (authChallenge)", got, authChallenge)
	}
}

// BenchmarkAuthCheck measures one digest check, the cost of each
// authenticated INVITE and REGISTER.
func BenchmarkAuthCheck(b *testing.B) {
	a := newAuth("dpbx", func(string) (string, bool) { return "secret", true })
	h := respond(&testing.T{}, a.challenge("192.0.2.1", false), "201", "secret")
	b.ReportAllocs()
	for b.Loop() {
		a.check(h, "INVITE", "192.0.2.1", "")
	}
}

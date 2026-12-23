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
		{"nonce from another address", "201", "secret", "192.0.2.2", 0, authBad},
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

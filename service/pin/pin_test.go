package pin

import (
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/otp"
)

func TestCheck(t *testing.T) {
	secret := otp.NewSecret()
	key, _ := otp.ParseSecret(secret)
	now := time.Unix(1_800_000_000, 0)
	code := otp.TOTP(key, now)
	cases := []struct {
		name  string
		c     module.Credentials
		entry string
		want  bool
	}{
		{"fixed", module.Credentials{PIN: "4321"}, "4321", true},
		{"fixed wrong", module.Credentials{PIN: "4321"}, "1234", false},
		{"time", module.Credentials{TOTP: secret}, code, true},
		{"both", module.Credentials{PIN: "4321", TOTP: secret}, "4321" + code, true},
		{"both, PIN wrong", module.Credentials{PIN: "4321", TOTP: secret}, "4322" + code, false},
		{"both, no PIN", module.Credentials{PIN: "4321", TOTP: secret}, code, false},
		{"none", module.Credentials{}, "", false},
	}
	for i, c := range cases {
		var k Checker
		// Each case has its own user, so that the replay check of one
		// case does not change another.
		if got := k.Check(string(rune('a'+i)), c.c, c.entry, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestLockout checks that MaxFailures failures lock a user out, also
// with the correct PIN, until LockTime is over.
func TestLockout(t *testing.T) {
	var k Checker
	c := module.Credentials{PIN: "4321"}
	now := time.Unix(1_800_000_000, 0)
	for range MaxFailures {
		k.Check("201", c, "0000", now)
	}
	if k.Check("201", c, "4321", now) {
		t.Fatal("the correct PIN worked in the lockout")
	}
	if !k.Check("202", c, "4321", now) {
		t.Error("the lockout of one user locked another")
	}
	if !k.Check("201", c, "4321", now.Add(LockTime+time.Second)) {
		t.Error("the lockout did not end")
	}
	// Failures older than Window do not count.
	for i := range MaxFailures - 1 {
		k.Check("203", c, "0000", now.Add(time.Duration(i)*Window))
	}
	if !k.Check("203", c, "4321", now.Add(4*Window)) {
		t.Error("old failures caused a lockout")
	}
}

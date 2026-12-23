package otp

import (
	"testing"
	"time"
)

// rfcKey is the SHA-1 key of the test vectors of RFC 6238 appendix B.
var rfcKey = []byte("12345678901234567890")

// TestHOTPVectors checks the test vectors of RFC 6238 appendix B (8
// digits, SHA-1) and RFC 4226 appendix D (6 digits).
func TestHOTPVectors(t *testing.T) {
	for _, v := range []struct {
		unix int64
		want string
	}{
		{59, "94287082"}, {1111111109, "07081804"}, {1111111111, "14050471"},
		{1234567890, "89005924"}, {2000000000, "69279037"}, {20000000000, "65353130"},
	} {
		if got := HOTP(rfcKey, uint64(StepAt(time.Unix(v.unix, 0))), 8); got != v.want {
			t.Errorf("T=%d: %s, want %s", v.unix, got, v.want)
		}
	}
	for i, want := range []string{"755224", "287082", "359152", "969429", "338314"} {
		if got := HOTP(rfcKey, uint64(i), 6); got != want {
			t.Errorf("counter %d: %s, want %s", i, got, want)
		}
	}
}

func TestSecret(t *testing.T) {
	s := NewSecret()
	key, err := ParseSecret(s)
	if err != nil || len(key) != SecretLen {
		t.Fatalf("%q: %v, %d bytes", s, err, len(key))
	}
	if k, err := ParseSecret("gezd gnbv-gy3t qojq gezd gnbv gy3t qojq"); err != nil || string(k) != string(rfcKey) {
		t.Errorf("grouped lower-case secret: %q, %v", k, err)
	}
	if _, err := ParseSecret("not base32!"); err == nil {
		t.Error("no error for a bad secret")
	}
	if u := URI("D-PBX", "201", "ABC"); u != "otpauth://totp/D-PBX:201?issuer=D-PBX&secret=ABC" {
		t.Errorf("URI %s", u)
	}
}

// TestVerify checks the window of one step and the replay check.
func TestVerify(t *testing.T) {
	var v Verifier
	now := time.Unix(1_800_000_000, 0)
	pin := TOTP(rfcKey, now.Add(-Step))
	if !v.Verify("201", rfcKey, pin, now) {
		t.Fatal("the PIN of the step before was not accepted")
	}
	if v.Verify("201", rfcKey, pin, now) {
		t.Error("the same PIN was accepted twice")
	}
	if !v.Verify("202", rfcKey, pin, now) {
		t.Error("the replay check of one user blocked another user")
	}
	if v.Verify("201", rfcKey, TOTP(rfcKey, now.Add(-2*Step)), now) {
		t.Error("a PIN two steps old was accepted")
	}
	if !v.Verify("201", rfcKey, TOTP(rfcKey, now), now) {
		t.Error("the current PIN was not accepted after the PIN of the step before")
	}
	if v.Verify("201", rfcKey, "12345", now) {
		t.Error("a short PIN was accepted")
	}
}

// BenchmarkVerify measures a failed check, which computes three PINs.
func BenchmarkVerify(b *testing.B) {
	var v Verifier
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		v.Verify("201", rfcKey, "000000", now)
	}
}

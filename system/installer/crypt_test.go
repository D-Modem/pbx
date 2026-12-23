package installer

import "testing"

// TestSHA512Crypt checks the test vectors of the SHA-crypt
// specification.
func TestSHA512Crypt(t *testing.T) {
	for _, v := range []struct{ setting, pw, want string }{
		{"$6$saltstring", "Hello world!",
			"$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"},
		{"$6$rounds=10000$saltstringsaltstring", "Hello world!",
			"$6$rounds=10000$saltstringsaltst$OW1/O6BYHV6BcXZu8QVeXbDWra3Oeqh0sbHbbMCVNSnCM/UrjmM0Dp8vOuZeHBy/YTBmSK6H9qs/y3RnOaw5v."},
		{"$6$rounds=5000$toolongsaltstring", "This is just a test",
			"$6$rounds=5000$toolongsaltstrin$lQ8jolhgVRVhY4b5pZKaysCLi0QBxGoNeKQzQ3glMhwllF7oGDZxUhx1yxdYcz/e1JSbq3y6JMxxl8audkUEm0"},
		{"$6$rounds=1400$anotherlongsaltstring", "a very much longer text to encrypt.  This one even stretches over morethan one line.",
			"$6$rounds=1400$anotherlongsalts$POfYwTEok97VWcjxIiSOjiykti.o/pQs.wPvMxQ6Fm7I6IoYN3CmLs66x9t0oSwbtEW7o7UmJEiDwGqd8p4ur1"},
		{"$6$rounds=10$roundstoolow", "the minimum number is still observed",
			"$6$rounds=1000$roundstoolow$kUMsbe306n21p9R.FRkW3IGn.S9NPN0x50YhH1xhLsPuWGsUSklZt58jaTfF4ZEQpyUNGc0dqbpBYYBaHHrsX."},
	} {
		got, err := sha512Crypt(v.pw, v.setting)
		if err != nil || got != v.want {
			t.Errorf("%s: got %s %v, want %s", v.setting, got, err, v.want)
		}
		if !CheckPassword(v.pw, v.want) || CheckPassword(v.pw+"x", v.want) {
			t.Errorf("%s: CheckPassword is wrong", v.setting)
		}
	}
	h, err := HashPassword("secret")
	if err != nil || !CheckPassword("secret", h) || !IsHash(h) || IsHash("secret") {
		t.Errorf("HashPassword: %s %v", h, err)
	}
}

// BenchmarkHashPassword measures one hash with the default 5000 rounds.
func BenchmarkHashPassword(b *testing.B) {
	for b.Loop() {
		HashPassword("a password")
	}
}

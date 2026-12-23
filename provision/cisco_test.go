package provision

import "testing"

func TestMD5Crypt(t *testing.T) {
	// The value of "openssl passwd -1 -salt saltsalt password".
	if got := md5Crypt("password", "saltsalt"); got != "$1$saltsalt$qjXMvbEw8oaL.CzflDtaK/" {
		t.Errorf("md5Crypt = %s", got)
	}
	a, b := ciscoType5("pw", "seed"), ciscoType5("pw", "seed")
	if a != b || len(a) != len("$1$abcd$")+22 || a == ciscoType5("pw", "other") {
		t.Errorf("ciscoType5 = %s, %s", a, b)
	}
}

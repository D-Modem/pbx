package provision

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

// itoa64 is the alphabet of crypt(3) hashes.
const itoa64 = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// ciscoType5 returns a Cisco IOS "secret 5" hash (MD5-crypt) of a
// password. Thus, a TFTP file can set a local IOS user and have only the
// hash, not the password. The salt comes from seed, so that the same
// device gets the same file each time.
//
//   - password: the password.
//   - seed: a secret of the device, for example its token.
func ciscoType5(password, seed string) string {
	mac := hmac.New(sha256.New, []byte(seed))
	mac.Write([]byte(password))
	sum := mac.Sum(nil)
	salt := make([]byte, 4) // IOS uses a salt of 4 characters
	for i := range salt {
		salt[i] = itoa64[sum[i]&0x3f]
	}
	return md5Crypt(password, string(salt))
}

// ciscoOnce returns the one-time password of the "once" first_secret
// mode. Stage 1 sends it as plain text over TFTP; stage 2 replaces it
// with the admin password over SSH. It comes from the token, so that the
// same device gets the same file each time. In a preview the token is
// masked, and so is the result.
//
//   - token: the provisioning token of the device.
func ciscoOnce(token string) string {
	if token == mask {
		return mask
	}
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("dpbx-once"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))[:20]
}

// md5Crypt is the MD5-crypt algorithm of FreeBSD ("$1$"), which Cisco
// IOS uses for "secret 5".
//
//   - salt: up to 8 characters of itoa64.
func md5Crypt(password, salt string) string {
	const magic = "$1$"
	if len(salt) > 8 {
		salt = salt[:8]
	}
	pw := []byte(password)
	alt := md5.Sum([]byte(password + salt + password))

	ctx := md5.New()
	ctx.Write([]byte(password + magic + salt))
	for i := len(pw); i > 0; i -= 16 {
		ctx.Write(alt[:min(16, i)])
	}
	for i := len(pw); i > 0; i >>= 1 {
		if i&1 != 0 {
			ctx.Write([]byte{0})
		} else if len(pw) > 0 {
			ctx.Write(pw[:1])
		}
	}
	final := ctx.Sum(nil)

	// 1,000 rounds, to make a guess slow.
	for i := range 1000 {
		c := md5.New()
		if i&1 != 0 {
			c.Write(pw)
		} else {
			c.Write(final)
		}
		if i%3 != 0 {
			c.Write([]byte(salt))
		}
		if i%7 != 0 {
			c.Write(pw)
		}
		if i&1 != 0 {
			c.Write(final)
		} else {
			c.Write(pw)
		}
		final = c.Sum(nil)
	}

	var b strings.Builder
	b.WriteString(magic + salt + "$")
	to64 := func(v uint32, n int) {
		for ; n > 0; n-- {
			b.WriteByte(itoa64[v&0x3f])
			v >>= 6
		}
	}
	for _, g := range [][3]int{{0, 6, 12}, {1, 7, 13}, {2, 8, 14}, {3, 9, 15}, {4, 10, 5}} {
		to64(uint32(final[g[0]])<<16|uint32(final[g[1]])<<8|uint32(final[g[2]]), 4)
	}
	to64(uint32(final[11]), 2)
	return b.String()
}

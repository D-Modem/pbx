package installer

import (
	"crypto/rand"
	"crypto/sha512"
	"crypto/subtle"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The SHA-512 crypt method ("$6$") of glibc and musl. The shadow file
// of the new system keeps the root password in this form. See
// https://www.akkadia.org/drepper/SHA-crypt.txt for the algorithm.

// cryptAlphabet is the base-64 alphabet of crypt.
const cryptAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// The rounds of SHA-512 crypt: the default, and the limits.
const (
	roundsDefault = 5000
	roundsMin     = 1000
	roundsMax     = 999999999
	// hashRounds are the rounds of a new hash. More rounds make each
	// guess of an attacker slower: about 0.1 s for each hash here.
	hashRounds = 500000
)

// HashPassword returns the SHA-512 crypt hash of a password with a new
// random salt of 16 characters and hashRounds rounds.
//
//   - password: the password.
func HashPassword(password string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	for i, v := range b {
		salt[i] = cryptAlphabet[int(v)%len(cryptAlphabet)]
	}
	return sha512Crypt(password, fmt.Sprintf("$6$rounds=%d$%s", hashRounds, salt))
}

// CheckPassword reports whether a password has a SHA-512 crypt hash.
//
//   - password: the password.
//   - hash: the hash, "$6$..." from HashPassword or a shadow file.
func CheckPassword(password, hash string) bool {
	got, err := sha512Crypt(password, hash)
	return err == nil && subtle.ConstantTimeCompare([]byte(got), []byte(hash)) == 1
}

// IsHash reports whether a string has the form of a SHA-512 crypt hash.
//
//   - s: the string.
func IsHash(s string) bool {
	_, _, _, err := parseSetting(s)
	return err == nil && strings.Count(s, "$") >= 3
}

// parseSetting reads "$6$[rounds=N$]salt[$hash]". It returns the salt
// (16 characters or less), the rounds, and whether the setting names
// the rounds.
//
//   - s: the setting or the full hash.
func parseSetting(s string) (salt string, rounds int, named bool, err error) {
	rest, ok := strings.CutPrefix(s, "$6$")
	if !ok {
		return "", 0, false, errors.New("crypt: not a SHA-512 hash")
	}
	rounds = roundsDefault
	if r, ok := strings.CutPrefix(rest, "rounds="); ok {
		n, tail, found := strings.Cut(r, "$")
		v, perr := strconv.Atoi(n)
		if !found || perr != nil {
			return "", 0, false, errors.New("crypt: bad rounds")
		}
		rounds, named, rest = min(max(v, roundsMin), roundsMax), true, tail
	}
	salt, _, _ = strings.Cut(rest, "$")
	if len(salt) > 16 {
		salt = salt[:16]
	}
	return salt, rounds, named, nil
}

// sha512Crypt computes the hash of a password for a setting.
//
//   - password: the password.
//   - setting: "$6$salt" or "$6$rounds=N$salt", or a full hash.
func sha512Crypt(password, setting string) (string, error) {
	salt, rounds, named, err := parseSetting(setting)
	if err != nil {
		return "", err
	}
	pw, sl := []byte(password), []byte(salt)

	// Digest B: password, salt, password.
	h := sha512.New()
	h.Write(pw)
	h.Write(sl)
	h.Write(pw)
	b := h.Sum(nil)

	// Digest A: password, salt, then B for each byte of the password,
	// then B or the password for each bit of the password length.
	h.Reset()
	h.Write(pw)
	h.Write(sl)
	h.Write(repeat(b, len(pw)))
	for n := len(pw); n > 0; n >>= 1 {
		if n&1 != 0 {
			h.Write(b)
		} else {
			h.Write(pw)
		}
	}
	a := h.Sum(nil)

	// The P and S sequences.
	h.Reset()
	for range pw {
		h.Write(pw)
	}
	p := repeat(h.Sum(nil), len(pw))
	h.Reset()
	for range 16 + int(a[0]) {
		h.Write(sl)
	}
	s := repeat(h.Sum(nil), len(sl))

	// The rounds.
	c := a
	for i := range rounds {
		h.Reset()
		if i&1 != 0 {
			h.Write(p)
		} else {
			h.Write(c)
		}
		if i%3 != 0 {
			h.Write(s)
		}
		if i%7 != 0 {
			h.Write(p)
		}
		if i&1 != 0 {
			h.Write(c)
		} else {
			h.Write(p)
		}
		c = h.Sum(c[:0])
	}

	var out strings.Builder
	out.WriteString("$6$")
	if named {
		out.WriteString("rounds=" + strconv.Itoa(rounds) + "$")
	}
	out.WriteString(salt + "$")
	// The bytes go out in groups of three, in a fixed order.
	order := [][3]int{
		{0, 21, 42}, {22, 43, 1}, {44, 2, 23}, {3, 24, 45}, {25, 46, 4}, {47, 5, 26}, {6, 27, 48},
		{28, 49, 7}, {50, 8, 29}, {9, 30, 51}, {31, 52, 10}, {53, 11, 32}, {12, 33, 54}, {34, 55, 13},
		{56, 14, 35}, {15, 36, 57}, {37, 58, 16}, {59, 17, 38}, {18, 39, 60}, {40, 61, 19}, {62, 20, 41},
	}
	for _, g := range order {
		b64(&out, uint(c[g[0]])<<16|uint(c[g[1]])<<8|uint(c[g[2]]), 4)
	}
	b64(&out, uint(c[63]), 2)
	return out.String(), nil
}

// repeat returns n bytes of a digest, repeated as necessary.
//
//   - d: the digest.
//   - n: the length.
func repeat(d []byte, n int) []byte {
	out := make([]byte, 0, n)
	for len(out) < n {
		out = append(out, d[:min(len(d), n-len(out))]...)
	}
	return out
}

// b64 writes the low 6-bit groups of a value, low group first.
//
//   - out: the output.
//   - v: the value.
//   - n: the number of characters.
func b64(out *strings.Builder, v uint, n int) {
	for range n {
		out.WriteByte(cryptAlphabet[v&0x3f])
		v >>= 6
	}
}

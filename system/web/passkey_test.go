package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// testRPID and testOrigin are the passkey settings of the tests.
const (
	testRPID   = "pbx.example.com"
	testOrigin = "https://pbx.example.com"
)

// softKey is a software authenticator with one passkey, as a browser
// with a platform authenticator gives.
type softKey struct {
	key    *ecdsa.PrivateKey
	id     []byte // the credential ID
	user   []byte // the user handle of the passkey
	count  uint32
	origin string
}

// newSoftKey makes an authenticator with a new P-256 key.
func newSoftKey(t *testing.T) *softKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	rand.Read(id)
	return &softKey{key: key, id: id, origin: testOrigin}
}

// b64 is base64url with no padding, as WebAuthn JSON uses.
var b64 = base64.RawURLEncoding

// clientData returns the client data JSON of a request.
func (k *softKey) clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return b
}

// authData returns the authenticator data. With attested, it has the
// credential and its COSE key (a registration).
func (k *softKey) authData(attested bool) []byte {
	rp := sha256.Sum256([]byte(testRPID))
	var buf bytes.Buffer
	buf.Write(rp[:])
	flags := byte(0x05) // user present, user verified
	if attested {
		flags |= 0x40
	}
	buf.WriteByte(flags)
	k.count++
	binary.Write(&buf, binary.BigEndian, k.count)
	if attested {
		buf.Write(make([]byte, 16)) // no AAGUID
		binary.Write(&buf, binary.BigEndian, uint16(len(k.id)))
		buf.Write(k.id)
		x, y := make([]byte, 32), make([]byte, 32)
		k.key.PublicKey.X.FillBytes(x)
		k.key.PublicKey.Y.FillBytes(y)
		cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
		buf.Write(cose)
	}
	return buf.Bytes()
}

// options reads the challenge and the user handle of a begin answer.
func options(t *testing.T, res *http.Response) (challenge string, user []byte) {
	t.Helper()
	var v struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			User      struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal([]byte(body(t, res)), &v); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("begin: %s %v", res.Status, err)
	}
	user, _ = b64.DecodeString(v.PublicKey.User.ID)
	return v.PublicKey.Challenge, user
}

// create answers a registration request.
func (k *softKey) create(challenge string) []byte {
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": k.authData(true)})
	b, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(k.clientData("webauthn.create", challenge)),
			"attestationObject": b64.EncodeToString(att),
		},
		"clientExtensionResults": map[string]any{},
	})
	return b
}

// get answers a log-in request.
func (k *softKey) get(challenge string) []byte {
	ad := k.authData(false)
	cd := k.clientData("webauthn.get", challenge)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, k.key, digest[:])
	b, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON": b64.EncodeToString(cd), "authenticatorData": b64.EncodeToString(ad),
			"signature": b64.EncodeToString(sig), "userHandle": b64.EncodeToString(k.user),
		},
		"clientExtensionResults": map[string]any{},
	})
	return b
}

// postJSON sends a JSON POST with the CSRF header.
func postJSON(t *testing.T, c *http.Client, u, csrf string, body []byte) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// addPasskey registers the soft key for the logged-in administrator.
func addPasskey(t *testing.T, c *http.Client, base, csrf string, k *softKey) {
	t.Helper()
	challenge, user := options(t, postJSON(t, c, base+"/passkeys/new/begin", csrf, nil))
	k.user = user
	res := postJSON(t, c, base+"/passkeys/new/finish?name=Laptop", csrf, k.create(challenge))
	if b := body(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, "redirect") {
		t.Fatalf("finish: %s %s", res.Status, b)
	}
}

// passkeyGUI starts a GUI with passkeys.
func passkeyGUI(t *testing.T, second bool) (string, func() *http.Client) {
	t.Helper()
	srv, _, _, _ := testGUIConfig(t, nil, func(c *Config) {
		c.Passkeys = &PasskeyConfig{RPID: testRPID, SecondFactor: second}
	})
	return srv.URL, func() *http.Client { return client(t) }
}

// TestPasskeyLogin adds a passkey, then logs in with it and no
// password. A wrong signature does not log in.
func TestPasskeyLogin(t *testing.T) {
	base, newClient := passkeyGUI(t, false)
	c := newClient()
	csrf := logIn(t, c, base)
	k := newSoftKey(t)
	addPasskey(t, c, base, csrf, k)
	res, _ := c.Get(base + "/passkeys")
	if page := body(t, res); !strings.Contains(page, "Laptop") {
		t.Error("the Passkeys page does not show the new passkey")
	}

	// A new browser logs in with the passkey.
	c2 := newClient()
	res, _ = c2.Get(base + "/login")
	if page := body(t, res); !strings.Contains(page, "Log in with a passkey") {
		t.Error("the log-in page has no passkey button")
	}
	challenge, _ := options(t, postJSON(t, c2, base+"/login/passkey/begin", "", nil))
	res = postJSON(t, c2, base+"/login/passkey/finish", "", k.get(challenge))
	if b := body(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"redirect":"/"`) {
		t.Fatalf("passkey log-in: %s %s", res.Status, b)
	}
	if res, _ = c2.Get(base + "/"); res.StatusCode != http.StatusOK {
		t.Errorf("after the passkey log-in: %s", res.Status)
	}
	res.Body.Close()

	// Another key with the same credential ID fails.
	bad := newSoftKey(t)
	bad.id, bad.user = k.id, k.user
	c3 := newClient()
	challenge, _ = options(t, postJSON(t, c3, base+"/login/passkey/begin", "", nil))
	if res = postJSON(t, c3, base+"/login/passkey/finish", "", bad.get(challenge)); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a wrong key: %s", res.Status)
	}
	res.Body.Close()
	// An answer with no request (no cookie) fails.
	if res = postJSON(t, newClient(), base+"/login/passkey/finish", "", k.get(challenge)); res.StatusCode != http.StatusBadRequest {
		t.Errorf("no request: %s", res.Status)
	}
	res.Body.Close()
}

// TestPasskeySecondFactor needs the passkey after the password of a
// user that has one.
func TestPasskeySecondFactor(t *testing.T) {
	base, newClient := passkeyGUI(t, true)
	c := newClient()
	csrf := logIn(t, c, base) // no passkey yet: the password is enough
	k := newSoftKey(t)
	addPasskey(t, c, base, csrf, k)

	c2 := newClient()
	res, err := c2.PostForm(base+"/login", url.Values{"user": {"admin"}, "password": {"secret"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if loc := res.Header.Get("Location"); loc != "/login/second" {
		t.Fatalf("after the password: %s, want /login/second", loc)
	}
	if res, _ = c2.Get(base + "/"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("before the passkey: %s, want a redirect", res.Status)
	}
	res.Body.Close()
	challenge, _ := options(t, postJSON(t, c2, base+"/login/second/begin", "", nil))
	res = postJSON(t, c2, base+"/login/second/finish", "", k.get(challenge))
	if b := body(t, res); res.StatusCode != http.StatusOK {
		t.Fatalf("second step: %s %s", res.Status, b)
	}
	if res, _ = c2.Get(base + "/"); res.StatusCode != http.StatusOK {
		t.Errorf("after the passkey: %s", res.Status)
	}
	res.Body.Close()
}

// TestPasskeyDelete removes a passkey; then it cannot log in.
func TestPasskeyDelete(t *testing.T) {
	srv, s, tenant, _ := testGUIConfig(t, nil, func(c *Config) { c.Passkeys = &PasskeyConfig{RPID: testRPID} })
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	k := newSoftKey(t)
	addPasskey(t, c, srv.URL, csrf, k)
	list, err := s.ListPasskeys(context.Background(), tenant, "admin:admin")
	if err != nil || len(list) != 1 {
		t.Fatalf("passkeys %v %v", list, err)
	}
	res, _ := c.PostForm(srv.URL+"/passkeys/"+itoa(list[0].ID)+"/delete", url.Values{"csrf": {csrf}})
	res.Body.Close()
	c2 := client(t)
	challenge, _ := options(t, postJSON(t, c2, srv.URL+"/login/passkey/begin", "", nil))
	if res = postJSON(t, c2, srv.URL+"/login/passkey/finish", "", k.get(challenge)); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a removed passkey: %s", res.Status)
	}
	res.Body.Close()
}

// TestPasskeyConfig needs rp_id.
func TestPasskeyConfig(t *testing.T) {
	s := &Server{cfg: Config{Passkeys: &PasskeyConfig{}}}
	if err := s.newPasskeys(); err == nil {
		t.Error("no rp_id: no error")
	}
}

package sso

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// fakeIdP is an OpenID Connect provider for the tests. It gives one code
// for each authorization request, and checks the PKCE verifier.
type fakeIdP struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	claims map[string]any // more claims of the ID token

	mu    sync.Mutex
	codes map[string]url.Values // the authorization request of each code
}

// newIdP starts a fake provider.
func newIdP(t *testing.T) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIdP{key: key, codes: map[string]url.Values{}, claims: map[string]any{}}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize", "token_endpoint": f.srv.URL + "/token",
			"jwks_uri": f.srv.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", f.token)
	return f
}

// authorize is the part of the provider that the browser sees: it
// returns the code for an authorization URL.
func (f *fakeIdP) authorize(t *testing.T, location string) (code, state string) {
	t.Helper()
	u, err := url.Parse(location)
	if err != nil || !strings.HasPrefix(location, f.srv.URL+"/authorize") {
		t.Fatalf("authorization URL %q", location)
	}
	q := u.Query()
	f.mu.Lock()
	defer f.mu.Unlock()
	code = "code" + q.Get("state")[:8]
	f.codes[code] = q
	return code, q.Get("state")
}

// token is the token endpoint.
func (f *fakeIdP) token(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	q, ok := f.codes[r.PostFormValue("code")]
	delete(f.codes, r.PostFormValue("code"))
	f.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") || q.Get("code_challenge_method") != "S256" {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	sig, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: f.key}, (&jose.SignerOptions{}).WithHeader("kid", "k1"))
	now := time.Now()
	claims := map[string]any{"iss": f.srv.URL, "aud": q.Get("client_id"), "sub": "u-123", "nonce": q.Get("nonce"),
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "email": "alice@example.com", "email_verified": true, "name": "Alice"}
	for k, v := range f.claims {
		claims[k] = v
	}
	raw, err := jwt.Signed(sig).Claims(claims).Serialize()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": raw, "expires_in": 3600})
}

// login runs a log-in of a provider: Begin, the provider, and Complete.
// It returns the result of Complete.
//
//   - tamper: changes the callback request before Complete; nil for none.
func login(t *testing.T, p *Provider, f *fakeIdP, tamper func(*http.Request)) (Identity, string, error) {
	t.Helper()
	w := httptest.NewRecorder()
	if err := p.Begin(w, httptest.NewRequest("GET", "/login/sso", nil), "admin"); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusFound {
		t.Fatalf("begin: %d", w.Code)
	}
	code, state := f.authorize(t, w.Header().Get("Location"))
	r := httptest.NewRequest("GET", CallbackPath+"?code="+code+"&state="+state, nil)
	for _, c := range w.Result().Cookies() {
		r.AddCookie(c)
	}
	if tamper != nil {
		tamper(r)
	}
	return p.Complete(httptest.NewRecorder(), r)
}

// TestLogin runs good and bad log-ins.
func TestLogin(t *testing.T) {
	f := newIdP(t)
	p, err := New(Config{Issuer: f.srv.URL, ClientID: "dpbx", ClientSecret: "s", BaseURL: "https://pbx.example.com/",
		Admins: []string{"Alice@Example.com"}, AdminGroups: []string{"pbx-admins"}})
	if err != nil {
		t.Fatal(err)
	}
	id, purpose, err := login(t, p, f, nil)
	if err != nil || purpose != "admin" || id.User != "alice@example.com" || id.Subject != "u-123" || id.Name != "Alice" {
		t.Fatalf("login: %+v %q %v", id, purpose, err)
	}
	if !p.Admin(id) {
		t.Error("alice is in admins")
	}

	// An email that is not verified does not name the user.
	f.claims = map[string]any{"email_verified": false, "preferred_username": "bob", "groups": []string{"staff", "pbx-admins"}}
	id, _, err = login(t, p, f, nil)
	if err != nil || id.User != "bob" || id.Email != "" || !p.Admin(id) {
		t.Fatalf("unverified: %+v %v", id, err)
	}
	f.claims["groups"] = []string{"staff"}
	if id, _, _ = login(t, p, f, nil); p.Admin(id) {
		t.Error("bob is not an admin without the group")
	}

	// A callback from another browser has no state cookie.
	if _, _, err := login(t, p, f, func(r *http.Request) { r.Header.Del("Cookie") }); err == nil {
		t.Error("no cookie")
	}
	// A state that is used once cannot be used again.
	var replay *http.Request
	if _, _, err := login(t, p, f, func(r *http.Request) { replay = r.Clone(r.Context()) }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Complete(httptest.NewRecorder(), replay); err == nil {
		t.Error("replay")
	}
	// A log-in after loginTime has expired.
	p.now = func() time.Time { return time.Now().Add(-loginTime - time.Second) }
	w := httptest.NewRecorder()
	_ = p.Begin(w, httptest.NewRequest("GET", "/login/sso", nil), "admin")
	p.now = time.Now
	code, state := f.authorize(t, w.Header().Get("Location"))
	r := httptest.NewRequest("GET", CallbackPath+"?code="+code+"&state="+state, nil)
	r.AddCookie(w.Result().Cookies()[0])
	if _, _, err := p.Complete(httptest.NewRecorder(), r); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("expired: %v", err)
	}
	// The provider refused.
	r = httptest.NewRequest("GET", CallbackPath+"?error=access_denied", nil)
	if _, _, err := p.Complete(httptest.NewRecorder(), r); err == nil {
		t.Error("access_denied")
	}
}

// TestValidate checks the configuration.
func TestValidate(t *testing.T) {
	for _, c := range []Config{{}, {Issuer: "x", ClientID: "y"}, {Issuer: "x", ClientID: "y", BaseURL: "ftp://a"}} {
		if err := c.Validate(); err == nil {
			t.Errorf("%+v: no error", c)
		}
	}
	c := Config{Issuer: "x", ClientID: "y", BaseURL: "https://a/"}
	if err := c.Validate(); err != nil || c.BaseURL != "https://a" || c.GroupsClaim != "groups" || c.Label == "" {
		t.Errorf("%+v %v", c, err)
	}
}

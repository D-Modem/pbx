package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/scim"
	"github.com/D-Modem/pbx/system/sso"
)

// TestSSORoutes checks the single sign-on button, the redirect to the
// identity provider, a bad callback and the SCIM API. The log-in itself
// has its test in package sso.
func TestSSORoutes(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": "https://other.example.com",
			"authorization_endpoint": "https://idp.example.com/authorize", "token_endpoint": "https://idp.example.com/token",
			"jwks_uri": "https://idp.example.com/keys"})
	}))
	defer idp.Close()
	const token = "0123456789abcdefghijk"
	srv, st, tenant, _ := testGUIConfig(t, nil, func(c *Config) {
		c.SSO = &sso.Config{Issuer: idp.URL, ClientID: "dpbx", BaseURL: "https://pbx.example.com", Label: "Log in with Entra", Portal: true}
		c.SCIM = &scim.Config{Token: token}
	})
	c := client(t)
	for path, want := range map[string]string{"/login": `href="/login/sso">Log in with Entra`, "/phone/login": `href="/phone/login/sso"`} {
		res, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if b := body(t, res); !strings.Contains(b, want) {
			t.Errorf("%s has no button %q", path, want)
		}
	}

	// The issuer of the stub does not agree, so the discovery fails.
	res, err := c.Get(srv.URL + "/login/sso")
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusBadGateway {
		t.Errorf("begin with a bad provider: %s", res.Status)
	}
	res, err = c.Get(srv.URL + sso.CallbackPath + "?code=x&state=y")
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("callback with no state: %s", res.Status)
	}

	// SCIM makes an extension.
	req, _ := http.NewRequest("POST", srv.URL+scim.Prefix+"/Users", strings.NewReader(`{"userName":"alice@example.com","displayName":"Alice"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	res, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != http.StatusCreated {
		t.Fatalf("scim: %s", res.Status)
	}
	exts, err := st.ListExtensions(t.Context(), tenant)
	if err != nil || len(exts) == 0 || exts[len(exts)-1].DirectoryUser != "alice@example.com" || exts[len(exts)-1].SIPSecret == "" {
		t.Errorf("extensions %+v %v", exts, err)
	}
}

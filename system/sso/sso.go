// Package sso logs users in to the web GUI with OpenID Connect: Microsoft
// Entra ID, Google Workspace, Okta, Keycloak, Authentik and other
// identity providers.
//
// The flow is the authorization code flow with PKCE. The state, the
// nonce and the PKCE verifier stay in the memory of the server, and a
// cookie binds them to the browser that started the log-in.
package sso

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// CallbackPath is the path of the redirect URI. Register
// <base_url>/sso/callback at the identity provider.
const CallbackPath = "/sso/callback"

// stateCookie binds a log-in to the browser that started it.
const stateCookie = "dpbx_sso"

// loginTime is the time that a user has to complete a log-in at the
// identity provider.
const loginTime = 10 * time.Minute

// maxPending limits the log-ins that are not complete, so that many
// started log-ins cannot fill the memory.
const maxPending = 1000

// Config is the "sso" object of the "web" object.
type Config struct {
	Issuer       string   `json:"issuer"`        // the issuer URL, for example https://login.microsoftonline.com/<tenant>/v2.0
	ClientID     string   `json:"client_id"`     // the client ID of the application at the identity provider
	ClientSecret string   `json:"client_secret"` // the client secret; empty for a public client
	BaseURL      string   `json:"base_url"`      // the address of the GUI as the browser sees it, for example https://pbx.example.com
	Label        string   `json:"label"`         // the text of the button; default "Log in with single sign-on"
	Scopes       []string `json:"scopes"`        // more scopes after "openid email profile"
	// UserClaim is the claim that names the user; default "email",
	// then "preferred_username", then "sub".
	UserClaim string `json:"user_claim"`
	// GroupsClaim is the claim with the groups or roles; default
	// "groups". Entra ID sends the group IDs, or "roles" for app roles.
	GroupsClaim string `json:"groups_claim"`
	// Admins and AdminGroups are the users and the groups that can log
	// in as administrator. Both empty: no user is an administrator.
	Admins      []string `json:"admins"`
	AdminGroups []string `json:"admin_groups"`
	// Portal lets the users log in to the user portal (/phone): the
	// user must be the directory user of an extension.
	Portal bool `json:"portal"`
}

// Validate checks the configuration and fills in the defaults.
func (c *Config) Validate() error {
	if c.Issuer == "" || c.ClientID == "" {
		return errors.New("sso: issuer and client_id are necessary")
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("sso: base_url %q is not an http or https address", c.BaseURL)
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.Label == "" {
		c.Label = "Log in with single sign-on"
	}
	if c.GroupsClaim == "" {
		c.GroupsClaim = "groups"
	}
	return nil
}

// Identity is the user that the identity provider confirmed.
type Identity struct {
	Subject string   // the "sub" claim: the fixed ID at the provider
	User    string   // the user name of UserClaim
	Email   string   // the "email" claim; empty if not sent
	Name    string   // the "name" claim
	Groups  []string // the claim of GroupsClaim
}

// pending is a log-in that is not complete.
type pending struct {
	nonce    string
	verifier string // the PKCE verifier
	purpose  string // what the log-in is for, for example "admin" or "phone"
	end      time.Time
}

// Provider runs the log-ins with one identity provider.
type Provider struct {
	cfg Config
	now func() time.Time

	mu       sync.Mutex
	pending  map[string]pending // by state
	oauth    *oauth2.Config     // nil before the discovery
	verifier *oidc.IDTokenVerifier
}

// New returns a provider. It does the discovery at the first log-in, so
// that D-PBX can start when the identity provider is not available.
//
//   - cfg: the "sso" object; New validates it.
func New(cfg Config) (*Provider, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Provider{cfg: cfg, now: time.Now, pending: map[string]pending{}}, nil
}

// Label returns the text of the log-in button.
func (p *Provider) Label() string { return p.cfg.Label }

// Portal tells if the users can log in to the user portal.
func (p *Provider) Portal() bool { return p.cfg.Portal }

// discover gets the configuration of the identity provider once. A
// failed discovery is tried again at the next log-in.
func (p *Provider) discover(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.oauth != nil {
		return p.oauth, p.verifier, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	op, err := oidc.NewProvider(ctx, p.cfg.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("sso: discovery of %s: %w", p.cfg.Issuer, err)
	}
	p.oauth = &oauth2.Config{
		ClientID: p.cfg.ClientID, ClientSecret: p.cfg.ClientSecret, Endpoint: op.Endpoint(),
		RedirectURL: p.cfg.BaseURL + CallbackPath,
		Scopes:      append([]string{oidc.ScopeOpenID, "email", "profile"}, p.cfg.Scopes...),
	}
	p.verifier = op.Verifier(&oidc.Config{ClientID: p.cfg.ClientID, Now: p.now})
	return p.oauth, p.verifier, nil
}

// Begin starts a log-in: it sets the state cookie and sends the browser
// to the identity provider.
//
//   - purpose: what the log-in is for; Complete returns it.
func (p *Provider) Begin(w http.ResponseWriter, r *http.Request, purpose string) error {
	oc, _, err := p.discover(r.Context())
	if err != nil {
		return err
	}
	state, nonce, verifier := random(), random(), oauth2.GenerateVerifier()
	if err := p.add(state, pending{nonce: nonce, verifier: verifier, purpose: purpose}); err != nil {
		return err
	}
	// SameSite Lax: the browser sends the cookie when the identity
	// provider sends it back to the callback.
	http.SetCookie(w, &http.Cookie{
		Name: stateCookie, Value: state, Path: CallbackPath, MaxAge: int(loginTime / time.Second),
		HttpOnly: true, Secure: strings.HasPrefix(p.cfg.BaseURL, "https:"), SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, oc.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
	return nil
}

// add keeps a pending log-in. It removes the old ones first.
func (p *Provider) add(state string, l pending) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for k, v := range p.pending {
		if now.After(v.end) {
			delete(p.pending, k)
		}
	}
	if len(p.pending) >= maxPending {
		return errors.New("sso: too many log-ins in progress; try again later")
	}
	l.end = now.Add(loginTime)
	p.pending[state] = l
	return nil
}

// take removes and returns the pending log-in of a state.
func (p *Provider) take(state string) (pending, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l, ok := p.pending[state]
	delete(p.pending, state)
	return l, ok && !p.now().After(l.end)
}

// Complete completes a log-in at the callback: it checks the state,
// gets the tokens and checks the ID token.
//
// It returns the identity and the purpose of Begin.
func (p *Provider) Complete(w http.ResponseWriter, r *http.Request) (Identity, string, error) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		return Identity{}, "", fmt.Errorf("sso: the identity provider refused: %s %s", e, q.Get("error_description"))
	}
	c, err := r.Cookie(stateCookie)
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Path: CallbackPath, MaxAge: -1, HttpOnly: true, Secure: strings.HasPrefix(p.cfg.BaseURL, "https:"), SameSite: http.SameSiteLaxMode})
	state := q.Get("state")
	if err != nil || state == "" || c.Value != state {
		return Identity{}, "", errors.New("sso: the state does not agree; start the log-in again")
	}
	l, ok := p.take(state)
	if !ok {
		return Identity{}, "", errors.New("sso: the log-in expired; start it again")
	}
	oc, verifier, err := p.discover(r.Context())
	if err != nil {
		return Identity{}, "", err
	}
	tok, err := oc.Exchange(r.Context(), q.Get("code"), oauth2.VerifierOption(l.verifier))
	if err != nil {
		return Identity{}, "", fmt.Errorf("sso: get the token: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Identity{}, "", errors.New("sso: the token response has no id_token")
	}
	idt, err := verifier.Verify(r.Context(), raw)
	if err != nil {
		return Identity{}, "", fmt.Errorf("sso: the ID token: %w", err)
	}
	if idt.Nonce != l.nonce {
		return Identity{}, "", errors.New("sso: the nonce of the ID token does not agree")
	}
	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		return Identity{}, "", fmt.Errorf("sso: the claims: %w", err)
	}
	id, err := p.identity(idt.Subject, claims)
	return id, l.purpose, err
}

// identity reads an Identity from the claims of an ID token.
func (p *Provider) identity(sub string, claims map[string]any) (Identity, error) {
	str := func(k string) string { s, _ := claims[k].(string); return s }
	id := Identity{Subject: sub, Email: str("email"), Name: str("name")}
	// An email that the provider did not check cannot name the user.
	if v, ok := claims["email_verified"].(bool); ok && !v {
		id.Email = ""
	}
	for _, k := range []string{p.cfg.UserClaim, "email", "preferred_username", "sub"} {
		if k == "" {
			continue
		}
		if v := str(k); v != "" && (k != "email" || id.Email != "") {
			id.User = v
			break
		}
	}
	switch g := claims[p.cfg.GroupsClaim].(type) {
	case []any:
		for _, v := range g {
			if s, ok := v.(string); ok {
				id.Groups = append(id.Groups, s)
			}
		}
	case string:
		id.Groups = []string{g}
	}
	if id.User == "" {
		return id, errors.New("sso: the ID token names no user")
	}
	return id, nil
}

// Admin tells if an identity can log in as administrator: the user is
// in Admins, or a group is in AdminGroups. The compare of the users
// ignores the case.
func (p *Provider) Admin(id Identity) bool {
	for _, a := range p.cfg.Admins {
		if strings.EqualFold(a, id.User) || (id.Email != "" && strings.EqualFold(a, id.Email)) {
			return true
		}
	}
	for _, g := range id.Groups {
		if slices.Contains(p.cfg.AdminGroups, g) {
			return true
		}
	}
	return false
}

// random returns 32 random bytes in base64url.
func random() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

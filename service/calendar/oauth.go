package calendar

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// token gets and keeps an OAuth 2.0 access token (RFC 6749) with a
// refresh token or with client credentials.
type token struct {
	url  string     // the token endpoint
	form url.Values // the grant

	mu      sync.Mutex
	access  string
	expires time.Time
}

// get returns a valid access token. It asks for a new one 1 minute
// before the old one ends.
func (t *token) get(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.access != "" && time.Until(t.expires) > time.Minute {
		return t.access, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, strings.NewReader(t.form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	body, err := do(req)
	if err != nil {
		return "", fmt.Errorf("calendar: token: %w", err)
	}
	var res struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &res); err != nil || res.AccessToken == "" {
		return "", fmt.Errorf("calendar: token: no access_token in the answer")
	}
	t.access, t.expires = res.AccessToken, time.Now().Add(time.Duration(res.ExpiresIn)*time.Second)
	return t.access, nil
}

// getJSON sends a GET with a bearer token and decodes the JSON answer.
//
//   - header: more header fields; nil for none.
func getJSON(ctx context.Context, tok *token, u string, header http.Header, v any) error {
	access, err := tok.get(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	req.Header.Set("Authorization", "Bearer "+access)
	body, err := do(req)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

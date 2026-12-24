package crm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// client is the HTTP client of the connectors.
var client = &http.Client{Timeout: 30 * time.Second}

// maxBody is the most bytes of one answer.
const maxBody = 8 << 20

// doJSON sends a request and decodes the JSON answer.
//
//   - token: the bearer token; empty for none.
//   - in: the JSON body; nil for none.
//   - out: gets the answer; nil to drop it.
func doJSON(ctx context.Context, method, addr, token string, in, out any) error {
	auth := ""
	if token != "" {
		auth = "Bearer " + token
	}
	return doJSONAuth(ctx, method, addr, auth, in, out)
}

// doJSONAuth is doJSON with the full Authorization header; empty for
// none.
func doJSONAuth(ctx context.Context, method, addr, auth string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, addr, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &StatusError{Code: resp.StatusCode, Body: snippet(b)}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent || len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	return json.Unmarshal(b, out)
}

// StatusError is an answer of a CRM that is not 2xx.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Code, e.Body) }

// snippet returns the start of a body, on one line.
func snippet(b []byte) string {
	return strings.Join(strings.Fields(string(b[:min(len(b), 300)])), " ")
}

// tokenSource gets and keeps an OAuth access token, with the client
// credentials grant or the refresh token grant.
type tokenSource struct {
	url  string     // the token endpoint
	form url.Values // the form of the request

	mu      sync.Mutex
	token   string
	extra   map[string]any // the other fields of the answer, for example instance_url
	expires time.Time
}

// get returns a valid token. It asks for a new token one minute before
// the old token expires.
func (t *tokenSource) get(ctx context.Context) (string, map[string]any, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Now().Before(t.expires) {
		return t.token, t.extra, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, strings.NewReader(t.form.Encode()))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var ans map[string]any
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &ans) != nil {
		return "", nil, fmt.Errorf("token: HTTP %d: %s", resp.StatusCode, snippet(b))
	}
	tok, _ := ans["access_token"].(string)
	if tok == "" {
		return "", nil, fmt.Errorf("token: no access_token: %s", snippet(b))
	}
	life := 30 * time.Minute // Salesforce gives no expires_in
	if s, ok := ans["expires_in"].(float64); ok && s > 120 {
		life = time.Duration(s) * time.Second
	}
	t.token, t.extra, t.expires = tok, ans, time.Now().Add(life-time.Minute)
	return t.token, t.extra, nil
}

// reset forgets the token, for example after an answer 401.
func (t *tokenSource) reset() {
	t.mu.Lock()
	t.token = ""
	t.mu.Unlock()
}

// withToken runs f with a token. On an answer 401, it gets a new token
// and runs f again one time.
func withToken(ctx context.Context, t *tokenSource, f func(token string, extra map[string]any) error) error {
	for try := 0; ; try++ {
		tok, extra, err := t.get(ctx)
		if err != nil {
			return err
		}
		err = f(tok, extra)
		if se, ok := err.(*StatusError); ok && se.Code == http.StatusUnauthorized && try == 0 {
			t.reset()
			continue
		}
		return err
	}
}

// checkURL checks that a base address is http:// or https://, and
// removes the slash at the end.
func checkURL(name, v string) (string, error) {
	if !strings.HasPrefix(v, "https://") && !strings.HasPrefix(v, "http://") {
		return "", fmt.Errorf("crm: %s %q: use https://", name, v)
	}
	return strings.TrimRight(v, "/"), nil
}

// subject returns the title of a call in a CRM, for example "Inbound
// call from +15551234567".
func subject(c Call) string {
	if c.Inbound {
		return "Inbound call from " + c.Number
	}
	return "Outbound call to " + c.Number
}

// description returns the text of a call in a CRM.
func description(c Call) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Result: %s.", c.Result)
	if c.User != "" {
		fmt.Fprintf(&b, " User: %s.", c.User)
	}
	if c.Talk > 0 {
		fmt.Fprintf(&b, " Talk time: %s.", c.Talk.Round(time.Second))
	}
	if c.Recording {
		b.WriteString(" The call has a recording in D-PBX.")
	}
	fmt.Fprintf(&b, " Call ID: %s.", c.ID)
	return b.String()
}

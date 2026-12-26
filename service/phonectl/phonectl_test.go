package phonectl

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeSIP keeps the requests and texts that the controller sends.
type fakeSIP struct {
	method, event, ctype, body, text string
	addr                             string
}

// Request keeps the request.
func (f *fakeSIP) Request(_ context.Context, _, method, event, ctype string, body []byte) error {
	f.method, f.event, f.ctype, f.body = method, event, ctype, string(body)
	return nil
}

// Text keeps the text.
func (f *fakeSIP) Text(_ context.Context, _, text string) error { f.text = text; return nil }

// Addr returns the address of the test server.
func (f *fakeSIP) Addr(string) (string, bool) { return f.addr, f.addr != "" }

// TestUACSTA checks the CSTA XML of each action.
func TestUACSTA(t *testing.T) {
	f := &fakeSIP{}
	c := New(Config{}, f)
	for action, want := range map[string]string{
		Answer: "<AnswerCall", Hold: "<HoldCall", Resume: "<RetrieveCall", Hangup: "<ClearConnection",
	} {
		if err := c.Do(context.Background(), "20<1>", action); err != nil {
			t.Fatal(err)
		}
		if f.method != "INFO" || f.ctype != "application/csta+xml" || !strings.Contains(f.body, want) ||
			!strings.Contains(f.body, "<deviceID>20&lt;1&gt;</deviceID>") {
			t.Errorf("%s: %s %s %s", action, f.method, f.ctype, f.body)
		}
	}
	if err := c.Do(context.Background(), "201", "dance"); err == nil {
		t.Error("an unknown action passed")
	}
}

// TestNotify checks the NOTIFY method, which cannot hang up.
func TestNotify(t *testing.T) {
	f := &fakeSIP{}
	c := New(Config{Phones: map[string]PhoneConfig{"201": {Method: "notify"}}}, f)
	if err := c.Do(context.Background(), "201", Hold); err != nil || f.method != "NOTIFY" || f.event != "hold" {
		t.Errorf("hold: %v %s %s", err, f.method, f.event)
	}
	if err := c.Do(context.Background(), "201", Hangup); !errors.Is(err, ErrNotSupported) {
		t.Errorf("hangup: %v", err)
	}
	_ = c.Text(context.Background(), "201", "Call from ACME")
	if f.text != "Call from ACME" {
		t.Errorf("text %q", f.text)
	}
}

// phoneServer starts a test web server of a phone and returns its
// address and the last body that it received.
func phoneServer(t *testing.T, digest bool) (string, *string) {
	t.Helper()
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if digest && !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest realm="PUSH", nonce="abc", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		got = r.URL.Path + " " + r.Header.Get("Content-Type") + " " + string(b)
		if !digest {
			if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "pw" {
				w.WriteHeader(http.StatusUnauthorized)
			}
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), &got
}

// TestPush checks the Polycom and Cisco key presses.
func TestPush(t *testing.T) {
	for _, tc := range []struct {
		method, want string
		digest       bool
	}{
		{"polycom", "/push application/x-com-polycom-spipx <PolycomIPPhone><Data priority=\"Critical\">Key:Hold</Data></PolycomIPPhone>", true},
		{"cisco", "/CGI/Execute application/x-www-form-urlencoded XML=%3CCiscoIPPhoneExecute%3E%3CExecuteItem+Priority%3D%220%22+URL%3D%22Key%3AHold%22%2F%3E%3C%2FCiscoIPPhoneExecute%3E", false},
	} {
		addr, got := phoneServer(t, tc.digest)
		f := &fakeSIP{addr: addr}
		c := New(Config{Default: PhoneConfig{Method: tc.method, User: "admin", Password: "pw"}}, f)
		c.port = func(bool) string { return "" }
		if err := c.Do(context.Background(), "201", Hold); err != nil {
			t.Fatalf("%s: %v", tc.method, err)
		}
		if *got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.method, *got, tc.want)
		}
	}
}

// TestValidate checks the configuration checks.
func TestValidate(t *testing.T) {
	for _, c := range []Config{
		{Default: PhoneConfig{Method: "telnet"}},
		{Phones: map[string]PhoneConfig{"1": {Method: "cisco", Keys: map[string]string{"dance": "Key:Soft1"}}}},
		{Phones: map[string]PhoneConfig{"1": {Method: "cisco", Keys: map[string]string{"hold": "<x>"}}}},
	} {
		if c.Validate() == nil {
			t.Errorf("%+v passed", c)
		}
	}
	ok := Config{Phones: map[string]PhoneConfig{"1": {Method: "polycom", Keys: map[string]string{"hangup": "Key:Soft4"}}}}
	if err := ok.Validate(); err != nil {
		t.Error(err)
	}
}

// TestChallenge checks the parse of a digest challenge.
func TestChallenge(t *testing.T) {
	p := parseChallenge(`realm="a, b", nonce="n1", qop="auth", stale=false`)
	if p["realm"] != "a, b" || p["nonce"] != "n1" || p["qop"] != "auth" || p["stale"] != "false" {
		t.Errorf("%v", p)
	}
}

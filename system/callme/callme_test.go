package callme

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/guard"

	"github.com/D-Modem/pbx/service/brand"
)

// fakeDial is an Originator that records the calls. Each call answers
// and runs until end closes.
type fakeDial struct {
	mu    sync.Mutex
	calls []string // "target dest user name context"
	end   chan struct{}
}

func (d *fakeDial) originate(target, dest string, c guard.Caller, ring time.Duration) (string, <-chan error, error) {
	d.mu.Lock()
	d.calls = append(d.calls, strings.Join([]string{target, dest, c.User, c.Name, c.Context}, " "))
	d.mu.Unlock()
	done := make(chan error, 1)
	go func() { <-d.end; done <- nil }()
	return "leg", done, nil
}

func (d *fakeDial) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

// newServer makes a server with a fake dialer and a fixed clock.
func newServer(t *testing.T, cfg Config) (*Server, *fakeDial, *time.Time) {
	t.Helper()
	d := &fakeDial{end: make(chan struct{})}
	cfg.Target = "sip:{number}@pstn"
	cfg.Exten = "600"
	s, err := New(cfg, d.originate, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	t.Cleanup(func() { close(d.end); s.wg.Wait() })
	return s, d, &now
}

// post sends a form request from an address and returns the status.
func post(s *Server, ip, number string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/call", strings.NewReader(url.Values{"number": {number}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = ip + ":40000"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

// TestCall checks a good request: the call goes to the cleaned number
// and routes to the exten.
func TestCall(t *testing.T) {
	s, d, _ := newServer(t, Config{})
	w := post(s, "192.0.2.1", "+1 (555) 123-4567")
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), "We will call you now") {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	for d.count() == 0 {
		time.Sleep(time.Millisecond)
	}
	if want := "sip:+15551234567@pstn 600 callme Web +15551234567 local"; d.calls[0] != want {
		t.Fatalf("call %q, want %q", d.calls[0], want)
	}
}

// TestRefused checks the limits: a bad number, a second call to one
// number, the calls at a time, and the requests of one address.
func TestRefused(t *testing.T) {
	s, _, now := newServer(t, Config{MaxCalls: 2, PerHour: 4, Numbers: `^[0-9]{10}$`})
	for _, tc := range []struct {
		ip, number string
		code       int
		text       string
	}{
		{"192.0.2.1", "911", http.StatusBadRequest, "not a phone number"},
		{"192.0.2.1", "5551234567", http.StatusAccepted, "call you now"},
		{"192.0.2.2", "555.123.4567", http.StatusTooManyRequests, "short time ago"},
		{"192.0.2.2", "5551234568", http.StatusAccepted, "call you now"},
		{"192.0.2.3", "5551234569", http.StatusTooManyRequests, "lines are busy"},
		{"192.0.2.1", "5551234569", http.StatusTooManyRequests, "lines are busy"},
		{"192.0.2.1", "5551234569", http.StatusTooManyRequests, "lines are busy"},
		{"192.0.2.1", "5551234569", http.StatusTooManyRequests, "Too many requests"},
	} {
		w := post(s, tc.ip, tc.number)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatalf("%s %s: status %d, want %d with %q: %s", tc.ip, tc.number, w.Code, tc.code, tc.text, w.Body)
		}
	}
	*now = now.Add(time.Hour)
	if w := post(s, "192.0.2.1", "5551234569"); !strings.Contains(w.Body.String(), "lines are busy") {
		t.Fatalf("after one hour: %d %s", w.Code, w.Body)
	}
}

// TestJSON checks a JSON request from an allowed origin, and the
// headers of the page.
func TestJSON(t *testing.T) {
	s, _, _ := newServer(t, Config{Origins: []string{"https://www.example.com"}})
	r := httptest.NewRequest("POST", "/call", strings.NewReader(`{"number":"5551234567"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://www.example.com")
	r.RemoteAddr = "192.0.2.1:40000"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusAccepted || got["ok"] != true {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if o := w.Header().Get("Access-Control-Allow-Origin"); o != "https://www.example.com" {
		t.Fatalf("CORS origin %q", o)
	}

	r = httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Origin", "https://evil.example.net")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="number"`) {
		t.Fatalf("page: %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS header for an origin that is not in the list")
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors https://www.example.com") {
		t.Fatalf("CSP %q", csp)
	}
}

// TestConfig checks the errors of the configuration.
func TestConfig(t *testing.T) {
	dial := (&fakeDial{}).originate
	for _, c := range []Config{
		{Exten: "600"},
		{Target: "sip:5551234567@pstn", Exten: "600"},
		{Target: "sip:{number}@pstn"},
		{Target: "sip:{number}@pstn", Exten: "600", Numbers: "("},
		{Target: "sip:{number}@pstn", Exten: "600", Origins: []string{"www.example.com"}},
		{Target: "sip:{number}@pstn", Exten: "600", Ring: -1},
	} {
		if _, err := New(c, dial, nil); err == nil {
			t.Errorf("%+v: no error", c)
		}
	}
}

// TestBrand shows the logo and the colors of the site, and the footer
// that no setting removes.
func TestBrand(t *testing.T) {
	logo := filepath.Join(t.TempDir(), "logo.png")
	if err := os.WriteFile(logo, []byte("\x89PNG"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _, _ := newServer(t, Config{Brand: brand.New(brand.Config{Look: brand.Look{Name: "Acme", Logo: logo, Layout: "centered", Colors: brand.Colors{Accent: "#00aa55"}}})})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	page := w.Body.String()
	for _, want := range []string{`src="data:image/png;base64,iVBORw=="`, `alt="Acme"`, "--accent: #00aa55;", `class="layout-centered"`,
		"Powered by D-Modem / D-PBX</a></footer></body>"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %q", want)
		}
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "img-src data:") {
		t.Errorf("CSP %q", csp)
	}
}

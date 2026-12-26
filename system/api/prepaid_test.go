package api

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/service/prepaid"
)

// TestPrepaidAPI checks the prepaid endpoints: add, top-up, list with
// no PIN, replace that keeps the balance and the PIN, delete, and 501
// with no app.prepaid.
func TestPrepaidAPI(t *testing.T) {
	st, err := prepaid.Open(filepath.Join(t.TempDir(), "prepaid.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Tokens: []string{HashToken(token)}}, Deps{Prepaid: func() *prepaid.Store { return st }})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	defer ts.Close()
	for _, c := range []struct {
		method, path, body string
		status             int
		has                string
	}{
		{"PUT", "/api/v1/prepaid/5551", `{"pin":"1234","balance":5}`, 200, `"balance":5`},
		{"POST", "/api/v1/prepaid/5551/topup", `{"amount":2.5}`, 200, `"balance":7.5`},
		{"POST", "/api/v1/prepaid/9999/topup", `{"amount":1}`, 404, "no such account"},
		{"PUT", "/api/v1/prepaid/5551", `{"note":"shop"}`, 200, `"has_pin":true,"balance":7.5`},
		{"PUT", "/api/v1/prepaid/5552", `{"pin":"12a"}`, 400, ""},
		{"GET", "/api/v1/prepaid", "", 200, `"note":"shop"`},
		{"DELETE", "/api/v1/prepaid/5551", "", 204, ""},
		{"DELETE", "/api/v1/prepaid/5551", "", 404, ""},
	} {
		code, body := do(t, ts, c.method, c.path, c.body)
		if code != c.status || !strings.Contains(body, c.has) || strings.Contains(body, "1234") {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	none, _ := New(Config{Tokens: []string{HashToken(token)}}, Deps{Prepaid: func() *prepaid.Store { return nil }})
	ts2 := httptest.NewServer(none)
	defer ts2.Close()
	if code, _ := do(t, ts2, "GET", "/api/v1/prepaid", ""); code != 501 {
		t.Errorf("no app.prepaid: %d, want 501", code)
	}
}

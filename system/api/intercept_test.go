package api

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/modules/intercept"
)

// TestChangedNumbersAPI checks the changed numbers endpoints, and 501
// with no app.intercept.
func TestChangedNumbersAPI(t *testing.T) {
	c, err := intercept.OpenChanges(filepath.Join(t.TempDir(), "changed.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Tokens: []string{HashToken(token)}}, Deps{Changes: func() *intercept.Changes { return c }})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	defer ts.Close()
	for _, tc := range []struct {
		method, path, body string
		status             int
		has                string
	}{
		{"PUT", "/api/v1/changed-numbers/5550100", `{"new":"5550199","connect":true}`, 200, `"connect":true`},
		{"PUT", "/api/v1/changed-numbers/5550100", `{"new":"x"}`, 400, "bad number"},
		{"GET", "/api/v1/changed-numbers", "", 200, `"old":"5550100","new":"5550199"`},
		{"DELETE", "/api/v1/changed-numbers/5550100", "", 204, ""},
		{"DELETE", "/api/v1/changed-numbers/5550100", "", 404, ""},
	} {
		code, body := do(t, ts, tc.method, tc.path, tc.body)
		if code != tc.status || !strings.Contains(body, tc.has) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, code, body)
		}
	}
	none, _ := New(Config{Tokens: []string{HashToken(token)}}, Deps{})
	ts2 := httptest.NewServer(none)
	defer ts2.Close()
	if code, _ := do(t, ts2, "GET", "/api/v1/changed-numbers", ""); code != 501 {
		t.Errorf("no app.intercept: %d, want 501", code)
	}
}

package web

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/modules/intercept"
)

// TestChangedNumbers adds a changed number with an end day, shows it,
// refuses a bad number and removes it.
func TestChangedNumbers(t *testing.T) {
	c0, err := intercept.OpenChanges(filepath.Join(t.TempDir(), "changed.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.Changes = func() *intercept.Changes { return c0 } })
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	post := func(path string, v url.Values) string {
		t.Helper()
		v.Set("csrf", csrf)
		res, err := c.PostForm(srv.URL+path, v)
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		return res.Header.Get("Location")
	}
	if loc := post("/changed-numbers", url.Values{"old": {"5550100"}, "new": {"5550199"}, "connect": {"yes"}, "until": {"2027-01-31"}, "note": {"moved"}}); loc != "/changed-numbers?done=put" {
		t.Errorf("put: %q", loc)
	}
	if loc := post("/changed-numbers", url.Values{"old": {"55<0"}, "new": {"1"}}); !strings.HasPrefix(loc, "/changed-numbers?error=") {
		t.Errorf("bad number: %q", loc)
	}
	res, err := c.Get(srv.URL + "/changed-numbers")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{"5550199", "2027-01-31", "moved", `class="yes">yes`, `href="/changed-numbers"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %q", want)
		}
	}
	if loc := post("/changed-numbers/delete", url.Values{"old": {"5550100"}}); loc != "/changed-numbers?done=delete" || len(c0.List()) != 0 {
		t.Errorf("delete: %q %v", loc, c0.List())
	}
}

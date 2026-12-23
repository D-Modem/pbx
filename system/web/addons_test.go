package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/addon"
)

// TestAddons edits an add-on through its page: the main settings, the
// full file, a refused file and a service action.
func TestAddons(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "bbs")
	os.WriteFile(prog, nil, 0o755)
	conf := filepath.Join(dir, "bbs.conf")
	os.WriteFile(conf, []byte("[general]\n; the name\nname = Old BBS\n"), 0o640)
	var calls []string
	run := func(_ context.Context, name string, args ...string) (string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == prog {
			if b, _ := os.ReadFile(args[1]); strings.Contains(string(b), "broken") {
				return "line 2: broken", os.ErrInvalid
			}
			return "configuration OK", nil
		}
		if len(args) == 2 && args[1] == "status" {
			return " * status: stopped", os.ErrNotExist // exit status 3
		}
		return "", nil // the other actions, rc-update
	}
	a := &addon.Addon{Name: "bbs", Title: "BBS", Program: prog, Service: "dmodem-bbs", Apply: "reload",
		Files:     []addon.File{{Name: "settings", Label: "Settings", Path: conf, Check: true}},
		CheckArgs: func(p string) []string { return []string{"-config", p, "check"} },
		Fields: []addon.Field{
			{Section: "general", Key: "name", Label: "Name"},
			{Section: "listen modem", Key: "header", Label: "Header", Kind: addon.Bool, Default: "no"},
		}}
	srv, _, _, _ := testGUIWith(t, func(d *Deps) {
		d.Addons = addon.New([]*addon.Addon{a, {Name: "login", Title: "dmodem-login", Program: filepath.Join(dir, "none")}}, run)
	})
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	get := func(path string) string {
		res, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		return body(t, res)
	}
	post := func(path string, v url.Values) (int, string) {
		v.Set("csrf", csrf)
		res, err := c.PostForm(srv.URL+path, v)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, body(t, res)
	}
	p := get("/addons/bbs")
	if !strings.Contains(p, `href="/addons/bbs"`) || strings.Contains(p, `href="/addons/login"`) {
		t.Fatal("the menu must show only the installed add-ons")
	}
	if !strings.Contains(p, `value="Old BBS"`) || !strings.Contains(p, ">start</button>") || !strings.Contains(p, "; the name") {
		t.Fatalf("page:\n%s", p)
	}
	if code, _ := post("/addons/bbs/settings", url.Values{"general.name": {"New BBS"}, "listen modem.header": {"yes"}}); code != http.StatusSeeOther {
		t.Fatalf("settings: %d", code)
	}
	if b, _ := os.ReadFile(conf); string(b) != "[general]\n; the name\nname = New BBS\n\n[listen modem]\nheader = yes\n" {
		t.Errorf("file %q", b)
	}
	// A file that the check refuses stays in the form, and the old file stays.
	code, page := post("/addons/bbs/files/settings", url.Values{"text": {"[general]\r\nname = broken"}})
	if code != http.StatusOK || !strings.Contains(page, "Not saved") || !strings.Contains(page, "line 2: broken") || !strings.Contains(page, "name = broken") {
		t.Fatalf("refused file: %d\n%s", code, page)
	}
	if b, _ := os.ReadFile(conf); !strings.Contains(string(b), "New BBS") {
		t.Errorf("the refused file replaced the old one: %q", b)
	}
	if code, _ := post("/addons/bbs/service/start", url.Values{}); code != http.StatusSeeOther {
		t.Errorf("start: %d", code)
	}
	found := false
	for _, c := range calls {
		found = found || c == "rc-service dmodem-bbs start"
	}
	if !found {
		t.Errorf("no start: %v", calls)
	}
	if res, _ := c.Get(srv.URL + "/addons/login"); res.StatusCode != http.StatusNotFound {
		t.Errorf("a missing add-on: %s", res.Status)
	}
}

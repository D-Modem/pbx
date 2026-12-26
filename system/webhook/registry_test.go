package webhook

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/api"
)

// apiCall sends a request to the control API with the token "t" and
// decodes the JSON answer into out (nil to drop it).
func apiCall(t *testing.T, srv *httptest.Server, method, path, body string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer t")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// TestRegistry checks the REST hooks of the API: a client adds a
// webhook, the webhook gets the events of its types, the list has no
// secret, a restart keeps the webhook, and a delete stops it.
func TestRegistry(t *testing.T) {
	rcv := &receiver{}
	target := httptest.NewServer(rcv)
	defer target.Close()
	file := filepath.Join(t.TempDir(), "hooks.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := api.NewHub()
	log := slog.New(slog.DiscardHandler)
	reg, err := NewRegistry(ctx, hub, file, testPolicy, log)
	if err != nil {
		t.Fatal(err)
	}
	s, err := api.New(api.Config{Tokens: []string{api.HashToken("t")}}, api.Deps{Events: hub, Hooks: reg})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	defer srv.Close()

	var added api.HookSpec
	if code := apiCall(t, srv, "POST", "/api/v1/hooks", `{"url":"`+target.URL+`","events":["voicemail.message"],"secret":"k"}`, &added); code != http.StatusCreated || added.ID == "" || added.Secret != "" {
		t.Fatalf("add: %d %+v", code, added)
	}
	if code := apiCall(t, srv, "POST", "/api/v1/hooks", `{"url":"ftp://x"}`, nil); code != http.StatusBadRequest {
		t.Errorf("a bad url: %d", code)
	}
	if code := apiCall(t, srv, "POST", "/api/v1/hooks", `{"url":"`+target.URL+`","events":["no.such"]}`, nil); code != http.StatusBadRequest {
		t.Errorf("a bad event: %d", code)
	}
	hub.Event("call.transcript", map[string]string{"x": "1"}) // another type: not sent
	hub.Event("voicemail.message", map[string]string{"box": "201"})
	wait(t, func() bool { return rcv.count() == 1 })
	rcv.mu.Lock()
	if sig := rcv.got[0].Header.Get("X-DPBX-Signature"); !strings.HasPrefix(sig, "sha256=") || !strings.Contains(string(rcv.body[0]), `"box":"201"`) {
		t.Errorf("delivery %q %s", sig, rcv.body[0])
	}
	rcv.mu.Unlock()

	var list []api.HookSpec
	if apiCall(t, srv, "GET", "/api/v1/hooks", "", &list); len(list) != 1 || list[0].ID != added.ID || list[0].Secret != "" {
		t.Errorf("list %+v", list)
	}
	var recent []api.Event
	if apiCall(t, srv, "GET", "/api/v1/events/recent?type=voicemail.message", "", &recent); len(recent) != 1 || recent[0].Type != "voicemail.message" {
		t.Errorf("recent %+v", recent)
	}
	if code := apiCall(t, srv, "GET", "/api/v1/events/recent?limit=99", "", nil); code != http.StatusBadRequest {
		t.Errorf("a bad limit: %d", code)
	}

	// A restart reads the file: the webhook and its secret stay.
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), `"secret": "k"`) {
		t.Errorf("file %s", b)
	}
	reg2, err := NewRegistry(ctx, api.NewHub(), file, testPolicy, log)
	if err != nil || len(reg2.ListHooks()) != 1 {
		t.Fatalf("restart: %v %+v", err, reg2.ListHooks())
	}

	if code := apiCall(t, srv, "DELETE", "/api/v1/hooks/"+added.ID, "", nil); code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}
	if code := apiCall(t, srv, "DELETE", "/api/v1/hooks/"+added.ID, "", nil); code != http.StatusNotFound {
		t.Errorf("delete again: %d", code)
	}
	hub.Event("voicemail.message", map[string]string{"box": "202"})
	if rcv.count() != 1 {
		t.Error("a deleted webhook got an event")
	}
	if b, _ := os.ReadFile(file); strings.TrimSpace(string(b)) != "[]" {
		t.Errorf("file after delete %s", b)
	}
}

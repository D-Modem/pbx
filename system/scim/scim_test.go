package scim

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// memStore is a store in memory.
type memStore struct {
	exts   []store.Extension
	next   int64
	locked map[int64]bool // ids that DeleteExtension refuses, as for a device line
}

func (m *memStore) ListExtensions(context.Context, int64) ([]store.Extension, error) {
	return append([]store.Extension(nil), m.exts...), nil
}

func (m *memStore) AddExtension(_ context.Context, _ int64, e store.Extension) (int64, error) {
	m.next++
	e.ID = m.next
	m.exts = append(m.exts, e)
	return e.ID, nil
}

func (m *memStore) UpdateExtension(_ context.Context, _ int64, e store.Extension) error {
	for i := range m.exts {
		if m.exts[i].ID == e.ID {
			m.exts[i] = e
			return nil
		}
	}
	return store.ErrNotFound
}

func (m *memStore) DeleteExtension(_ context.Context, _, id int64) error {
	if m.locked[id] {
		return errors.New("foreign key")
	}
	for i := range m.exts {
		if m.exts[i].ID == id {
			m.exts = append(m.exts[:i], m.exts[i+1:]...)
			return nil
		}
	}
	return store.ErrNotFound
}

const token = "0123456789abcdefghij"

// newTest returns a handler on a store with extension 200.
func newTest(t *testing.T) (*Handler, *memStore, *int) {
	t.Helper()
	ms := &memStore{exts: []store.Extension{{ID: 1, Number: "200", Name: "Front desk", Enabled: true}}, next: 1, locked: map[int64]bool{}}
	reloads := new(int)
	h, err := New(Config{Token: token, Numbers: "200-202"}, Deps{Store: ms, Secret: func() string { return "s3cret" },
		Reload: func(context.Context) error { *reloads++; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	return h, ms, reloads
}

// do sends a request and decodes the JSON reply into out, if not nil.
func do(t *testing.T, h http.Handler, method, path, body string, out any) int {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if out != nil && w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, w.Body)
		}
	}
	return w.Code
}

// TestLifecycle runs the calls of a directory: find, create, patch,
// replace and delete.
func TestLifecycle(t *testing.T) {
	h, ms, reloads := newTest(t)
	var list struct {
		TotalResults int     `json:"totalResults"`
		Resources    []*User `json:"Resources"`
	}
	if c := do(t, h, "GET", Prefix+`/Users?filter=userName+eq+"alice@example.com"`, "", &list); c != 200 || list.TotalResults != 0 {
		t.Fatalf("find: %d %+v", c, list)
	}

	// A new user with no phone number gets the first free number.
	var u User
	c := do(t, h, "POST", Prefix+"/Users", `{"schemas":["`+schemaUser+`"],"userName":"alice@example.com","externalId":"a1",
		"name":{"givenName":"Alice","familyName":"Smith"},"active":true}`, &u)
	if c != 201 || u.ID != "2" || u.PhoneNumbers[0].Value != "201" || u.DisplayName != "Alice Smith" {
		t.Fatalf("create: %d %+v", c, u)
	}
	e := ms.exts[1]
	if e.SIPSecret != "s3cret" || e.SIPUser != "201" || e.DirectoryUser != "alice@example.com" || e.ExternalID != "a1" || !e.Enabled {
		t.Errorf("extension %+v", e)
	}
	if c := do(t, h, "POST", Prefix+"/Users", `{"userName":"ALICE@example.com"}`, nil); c != 409 {
		t.Errorf("duplicate user: %d", c)
	}
	if c := do(t, h, "POST", Prefix+"/Users", `{"userName":"bob","phoneNumbers":[{"value":"200","type":"work"}]}`, nil); c != 409 {
		t.Errorf("used number: %d", c)
	}

	// The PATCH of Entra ID: a string boolean, and a filter path.
	c = do(t, h, "PATCH", Prefix+"/Users/2", `{"schemas":["`+schemaPatch+`"],"Operations":[
		{"op":"Replace","path":"active","value":"False"},
		{"op":"Add","path":"phoneNumbers[type eq \"work\"].value","value":"250"},
		{"op":"replace","value":{"displayName":"Alice Jones","title":"Boss"}}]}`, &u)
	if c != 200 || bool(*u.Active) || u.DisplayName != "Alice Jones" || u.PhoneNumbers[0].Value != "250" {
		t.Fatalf("patch: %d %+v", c, u)
	}
	if e := ms.exts[1]; e.Enabled || e.Number != "250" || e.SIPSecret != "s3cret" {
		t.Errorf("patched extension %+v", e)
	}

	// PUT keeps the number when it has no phone.
	c = do(t, h, "PUT", Prefix+"/Users/2", `{"userName":"alice@example.com","externalId":"a1","displayName":"Alice","active":true}`, &u)
	if c != 200 || ms.exts[1].Number != "250" || !ms.exts[1].Enabled {
		t.Fatalf("put: %d %+v", c, ms.exts[1])
	}

	if c := do(t, h, "GET", Prefix+`/Users?filter=externalId%20eq%20"a1"&count=5`, "", &list); c != 200 || list.TotalResults != 1 ||
		list.Resources[0].UserName != "alice@example.com" {
		t.Fatalf("filter: %d %+v", c, list)
	}
	if c := do(t, h, "GET", Prefix+"/Users?startIndex=2&count=1", "", &list); c != 200 || list.TotalResults != 2 ||
		len(list.Resources) != 1 || list.Resources[0].ID != "2" {
		t.Fatalf("paging: %d %+v", c, list)
	}
	if c := do(t, h, "GET", Prefix+`/Users?filter=title+gt+"x"`, "", nil); c != 400 {
		t.Errorf("bad filter: %d", c)
	}

	// A refused delete disables the extension and frees the user name.
	ms.locked[2] = true
	if c := do(t, h, "DELETE", Prefix+"/Users/2", "", nil); c != 204 || ms.exts[1].Enabled || ms.exts[1].DirectoryUser != "" {
		t.Fatalf("locked delete: %d %+v", c, ms.exts[1])
	}
	ms.locked[2] = false
	if c := do(t, h, "DELETE", Prefix+"/Users/2", "", nil); c != 204 || len(ms.exts) != 1 {
		t.Fatalf("delete: %d %+v", c, ms.exts)
	}
	if c := do(t, h, "GET", Prefix+"/Users/2", "", nil); c != 404 {
		t.Errorf("get removed: %d", c)
	}
	if *reloads != 5 {
		t.Errorf("%d reloads, want 5", *reloads)
	}
}

// TestRange checks the numbers of new users when the range is full.
func TestRange(t *testing.T) {
	h, _, _ := newTest(t)
	for i, want := range []int{201, 201, 507} {
		if c := do(t, h, "POST", Prefix+"/Users", `{"userName":"user`+string(rune('a'+i))+`"}`, nil); c != want {
			t.Errorf("user %d: %d, want %d", i, c, want)
		}
	}
}

// TestAuth checks the bearer token.
func TestAuth(t *testing.T) {
	h, _, _ := newTest(t)
	for _, auth := range []string{"", "Bearer wrong", "Basic " + token} {
		r := httptest.NewRequest("GET", Prefix+"/Users", nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Errorf("%q: %d", auth, w.Code)
		}
	}
	if c := do(t, h, "GET", Prefix+"/ServiceProviderConfig", "", nil); c != 200 {
		t.Errorf("service provider config: %d", c)
	}
	if _, err := New(Config{Token: "short"}, Deps{}); err == nil {
		t.Error("short token")
	}
	if _, err := New(Config{Token: token, Numbers: "9-1"}, Deps{}); err == nil {
		t.Error("bad range")
	}
}

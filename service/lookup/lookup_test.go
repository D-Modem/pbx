package lookup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/D-Modem/pbx/system/store/sqlite"
)

// newSet validates a configuration and opens it.
func newSet(t *testing.T, cfg Config) *Set {
	t.Helper()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	s, err := New(context.Background(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestValidate(t *testing.T) {
	bad := []Config{
		{Sources: map[string]SourceConfig{"a b": {Type: "http", URL: "http://x"}}},
		{Sources: map[string]SourceConfig{"a": {Type: "ftp"}}},
		{Sources: map[string]SourceConfig{"a": {Type: "sql", Database: "sqlite", Query: "SELECT 1"}}},
		{Sources: map[string]SourceConfig{"a": {Type: "http", URL: "file:///etc/passwd"}}},
		{Sources: map[string]SourceConfig{"a": {Type: "ldap", LDAP: &LDAPConfig{URL: "ldap://x", Filter: "(cn=x)"}}}},
		{Caller: &CallerConfig{Source: "none"}},
		{Events: &EventsConfig{Start: "start.py"}},
	}
	for i, c := range bad {
		if c.Validate() == nil {
			t.Errorf("%d: no error", i)
		}
	}
	ok := Config{Sources: map[string]SourceConfig{"crm": {Type: "http", URL: "https://x/{key}"}}, Caller: &CallerConfig{Source: "crm"}, Events: &EventsConfig{End: "end.lua"}}
	if err := ok.Validate(); err != nil || ok.Caller.Field != "name" || ok.Sources["crm"].Cache != 60 || ok.Events.Dir != "scripts" {
		t.Errorf("%v %+v", err, ok)
	}
}

// TestSQL reads a record, maps the fields, stores a record and reads it
// with no stale cache.
func TestSQL(t *testing.T) {
	dsn := "file:" + filepath.Join(t.TempDir(), "crm.db")
	s := newSet(t, Config{Sources: map[string]SourceConfig{"db": {Type: "sql", Database: "sqlite", DSN: dsn,
		Query:  "SELECT cust_name, account, vip FROM customers WHERE phone = ? OR mobile = ?",
		Insert: "INSERT INTO customers (phone, cust_name, account) VALUES ({phone}, {name}, {account})",
		Fields: map[string]string{"name": "cust_name", "account": "account", "vip": "vip"}}},
		Caller: &CallerConfig{Source: "db"}})
	db := s.sources["db"].src.(*sqlSource).db
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE customers (phone TEXT, mobile TEXT, cust_name TEXT, account TEXT, vip INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO customers VALUES ('+15551230000', '+15559990000', 'Ada', 'A-1', 1)"); err != nil {
		t.Fatal(err)
	}
	rec, err := s.Lookup(ctx, "db", "+15559990000")
	if err != nil || rec["name"] != "Ada" || rec["account"] != "A-1" || rec["vip"] != "1" || len(rec) != 3 {
		t.Fatalf("%v %v", err, rec)
	}
	if rec, err := s.Lookup(ctx, "db", "+1000"); err != nil || rec != nil {
		t.Fatalf("miss: %v %v", err, rec)
	}
	if err := s.Store(ctx, "db", Record{"phone": "+1000", "name": "Bob", "account": "B-2"}); err != nil {
		t.Fatal(err)
	}
	if name, ok := s.CallerName(ctx, "+1000"); !ok || name != "Bob" {
		t.Errorf("after store: %q %v", name, ok)
	}
	if _, err := s.Lookup(ctx, "nope", "1"); !errors.Is(err, ErrNoSource) {
		t.Errorf("no source: %v", err)
	}
}

// TestHTTP reads a record at a root path with a field map, uses the
// cache, and posts a record.
func TestHTTP(t *testing.T) {
	gets := 0
	var posted map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost:
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &posted)
		case r.URL.Query().Get("phone") == "+15551230000":
			gets++
			_, _ = io.WriteString(w, `{"data":[{"customer":{"name":"Ada","balance":12.5},"vip":true,"tags":["a"]}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	s := newSet(t, Config{Sources: map[string]SourceConfig{"api": {Type: "http", URL: srv.URL + "/c?phone={key}", StoreURL: srv.URL + "/notes",
		Root: "data", Headers: map[string]string{"Authorization": "Bearer k"},
		Fields: map[string]string{"name": "customer.name", "balance": "customer.balance", "vip": "vip", "tags": "tags"}}}})
	ctx := context.Background()
	for range 2 {
		rec, err := s.Lookup(ctx, "api", "+15551230000")
		if err != nil || rec["name"] != "Ada" || rec["balance"] != "12.5" || rec["vip"] != "1" || len(rec) != 3 {
			t.Fatalf("%v %v", err, rec)
		}
		rec["name"] = "changed" // a copy: the cache does not change
	}
	if gets != 1 {
		t.Errorf("%d GETs, want 1 (cache)", gets)
	}
	if rec, err := s.Lookup(ctx, "api", "+1"); err != nil || rec != nil {
		t.Errorf("404: %v %v", err, rec)
	}
	if err := s.Store(ctx, "api", Record{"note": "called"}); err != nil || posted["note"] != "called" {
		t.Errorf("%v %v", err, posted)
	}
}

// TestCacheExpires reads the source again after the cache time.
func TestCacheExpires(t *testing.T) {
	gets := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets++
		_, _ = io.WriteString(w, `{"name":"Ada"}`)
	}))
	defer srv.Close()
	s := newSet(t, Config{Sources: map[string]SourceConfig{"api": {Type: "http", URL: srv.URL + "/{key}", Cache: 10}}})
	now := time.Now()
	s.now = func() time.Time { return now }
	_, _ = s.Lookup(context.Background(), "api", "1")
	now = now.Add(11 * time.Second)
	_, _ = s.Lookup(context.Background(), "api", "1")
	if gets != 2 {
		t.Errorf("%d GETs", gets)
	}
	if err := s.Store(context.Background(), "api", Record{}); !errors.Is(err, ErrNoStore) {
		t.Errorf("%v", err)
	}
}

func TestHostOf(t *testing.T) {
	for in, want := range map[string]string{"ldap://dc1.example.com": "dc1.example.com", "ldaps://dc1:636/": "dc1", "ldap://[::1]:389": "::1"} {
		if got := hostOf(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

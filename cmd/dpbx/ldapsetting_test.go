package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/service/ldapdir"
)

// TestSetTopKey sets, replaces and removes a key and checks that the
// other keys keep their bytes.
func TestSetTopKey(t *testing.T) {
	cases := []struct{ name, doc, val, want string }{
		{"add", "{\n  \"a\": 1\n}\n", "2", "{\n  \"a\": 1,\n  \"ldap\": 2\n}\n"},
		{"add to empty", "{}", "2", "{\n  \"ldap\": 2\n}"},
		{"replace", "{\"a\": 1, \"ldap\": {\"x\": 1}, \"b\": [1]}", "3", "{\"a\": 1, \"ldap\": 3, \"b\": [1]}"},
		{"remove last", "{\"a\": 1, \"ldap\": {}}", "", "{\"a\": 1}"},
		{"remove first", "{\n  \"ldap\": {},\n  \"a\": 1\n}", "", "{\n  \"a\": 1\n}"},
		{"remove only", "{\"ldap\": {}}", "", "{\n}"},
		{"remove none", "{\"a\": 1}", "", "{\"a\": 1}"},
		{"nested same name", "{\"a\": {\"ldap\": 1}}", "2", "{\"a\": {\"ldap\": 1},\n  \"ldap\": 2}"},
	}
	for _, c := range cases {
		var val []byte
		if c.val != "" {
			val = []byte(c.val)
		}
		got, err := setTopKey([]byte(c.doc), "ldap", val)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
		if err == nil && !json.Valid(got) {
			t.Errorf("%s: not valid JSON: %s", c.name, got)
		}
	}
	if _, err := setTopKey([]byte("[1]"), "ldap", nil); err == nil {
		t.Error("an array must fail")
	}
}

// TestDirectorySetting saves a setting, loads it again, and turns it
// off.
func TestDirectorySetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dpbx.json")
	if err := os.WriteFile(path, []byte("{\n  \"sip\": {\"listen\": \"127.0.0.1:5060\"}\n}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	s := directorySetting{path: path}
	if _, on, err := s.Load(); err != nil || on {
		t.Fatalf("load: %v %v", on, err)
	}
	c := ldapdir.Config{URL: "ldap://dc1", BaseDN: "dc=example,dc=com", Voicemail: true}
	if err := s.Save(c, true); err != nil {
		t.Fatal(err)
	}
	got, on, err := s.Load()
	if err != nil || !on || got.URL != c.URL || !got.Voicemail {
		t.Fatalf("after save: %+v %v %v", got, on, err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "{\n  \"sip\": {\"listen\": \"127.0.0.1:5060\"},\n  \"ldap\": {") {
		t.Errorf("the other keys changed:\n%s", b)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if err := s.Save(c, false); err != nil {
		t.Fatal(err)
	}
	if _, on, _ := s.Load(); on {
		t.Error("still on")
	}
	if _, err := s.Test(t.Context(), ldapdir.Config{}); err == nil {
		t.Error("an empty setting must fail")
	}
}

// TestSaveAssetTag sets and removes the asset tag, and keeps the other
// settings of the file.
func TestSaveAssetTag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dpbx.json")
	if err := os.WriteFile(path, []byte("{\n  \"sip\": {\"listen\": \"127.0.0.1:5060\"}\n}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := saveAssetTag(path, `Rack "4"`); err != nil {
		t.Fatal(err)
	}
	cfg, err := readConfig(path)
	if err != nil || cfg.AssetTag != `Rack "4"` || len(cfg.SIP) == 0 {
		t.Fatalf("read: %+v %v", cfg, err)
	}
	if err := saveAssetTag(path, ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "asset_tag") {
		t.Fatalf("the key stays:\n%s", b)
	}
}

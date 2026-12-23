package main

import (
	"encoding/json"
	"testing"

	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/service/ldapdir"
	"github.com/D-Modem/pbx/service/voicemail"
)

// TestMergeLDAP checks that the directory users become SIP users,
// contacts and voicemail boxes, and that a box of the file keeps its
// settings.
func TestMergeLDAP(t *testing.T) {
	cfg := &fileConfig{
		SIP:       json.RawMessage(`{"users":{"201":"old","300":"keep"}}`),
		Voicemail: &voicemail.Config{Boxes: map[string]voicemail.Box{"202": {NoAttach: true}}},
	}
	users := []ldapdir.User{
		{Number: "201", Name: "Ann", Email: "ann@example.com", SIPSecret: "new"},
		{Number: "202", Name: "Bob", Email: "bob@example.com"},
		{Name: "No Number", Email: "x@example.com"},
	}
	n, err := mergeLDAP(cfg, users, true)
	if err != nil || n != 2 {
		t.Fatalf("n %d err %v", n, err)
	}
	var sc sip.Config
	if err := json.Unmarshal(cfg.SIP, &sc); err != nil {
		t.Fatal(err)
	}
	if sc.Users["201"] != "new" || sc.Users["300"] != "keep" || sc.Users["202"] != "" {
		t.Errorf("sip users %v", sc.Users)
	}
	if len(cfg.storeContacts) != 2 || cfg.storeContacts[1].Name != "Bob" {
		t.Errorf("contacts %v", cfg.storeContacts)
	}
	b := cfg.Voicemail.Boxes
	if b["201"].Email != "ann@example.com" || b["202"].Email != "bob@example.com" || !b["202"].NoAttach || len(b) != 2 {
		t.Errorf("boxes %v", b)
	}
}

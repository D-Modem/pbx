package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/service/ldapdir"
	"github.com/D-Modem/pbx/system/store"
	"github.com/D-Modem/pbx/system/web"
)

// scanOut is the output of dahdi_scan with a T1 card and an analog card.
const scanOut = `[1]
active=yes
alarms=OK
description=Wildcard TE121 Card 0
name=TE1/0/1
basechan=1
totchans=24
type=digital-T1
[2]
active=yes
alarms=UNCONFIGURED
description=Wildcard TDM400P REV I Board 5
basechan=25
totchans=4
type=analog
port=1,FXS
port=2,FXO
`

// TestParseDAHDIScan reads two spans.
func TestParseDAHDIScan(t *testing.T) {
	s := parseDAHDIScan(scanOut)
	if len(s) != 2 || s[0].Number != 1 || s[0].Channels != 24 || s[0].Law() != "ulaw" || s[0].ISDNType() != "pri" ||
		!s[0].Digital() || s[1].Digital() || s[1].BaseChan != 25 || len(s[1].Ports) != 2 || s[1].Alarms != "UNCONFIGURED" {
		t.Fatalf("%+v", s)
	}
}

// TestSetupFinish applies a full result: the database and the first
// user, the cards and the configuration file. A second Finish does not
// add the user again.
func TestSetupFinish(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dpbx.json")
	if err := os.WriteFile(path, []byte("{\n  \"sip\": {\"listen\": \"127.0.0.1:5060\"},\n  \"web\": {\"addr\": \"0.0.0.0:80\"}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dahdi := filepath.Join(dir, "dahdi")
	var ran []string
	run := func(_ context.Context, name string, args ...string) (string, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if name == "dahdi_genconf" {
			os.WriteFile(filepath.Join(dahdi, "system.conf"), []byte("span=1,1,0,esf,b8zs\nbchan=1-23\ndchan=24\necho_can=mg2,1-23\n"), 0o644)
		}
		return "", nil
	}
	d := setupDeps{path: path, run: run, dahdiDir: dahdi}
	os.Mkdir(filepath.Join(dir, "db"), 0o755)                      // the wizard makes folders only in /var/lib/dpbx
	if s, err := d.Spans(t.Context()); err != nil || len(s) != 0 { // the fake prints nothing
		t.Fatalf("spans %v %v", s, err)
	}
	h, _ := web.HashPassword("correct horse")
	r := web.SetupResult{AdminUser: "sydney", PasswordHash: h, EchoCanceller: "oslec",
		ISDN:     []web.SetupSpan{{Span: 1, Name: "span1", Type: "pri", Side: "user", Law: "ulaw", Channel: 1}},
		Database: "sqlite", DSN: filepath.Join(dir, "db", "dpbx.db"),
		LDAP: &ldapdir.Config{URL: "ldap://dc1", BaseDN: "dc=example,dc=com"},
		User: &store.Extension{Number: "200", SIPUser: "200", SIPSecret: "0123456789ab", Enabled: true}}
	for range 2 {
		if err := d.Finish(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if needsSetup(cfg) || cfg.Web.User != "sydney" || cfg.Web.Addr != "0.0.0.0:80" || cfg.Store.Database != "sqlite" ||
		cfg.LDAP == nil || cfg.ISDN == nil || len(cfg.ISDN.Spans) != 1 || string(cfg.SIP) != `{"listen": "127.0.0.1:5060"}` {
		t.Fatalf("config %+v", cfg)
	}
	s, err := store.Open(t.Context(), "sqlite", r.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ten, _ := s.Tenant(t.Context(), "default", false)
	if ex, err := s.ListExtensions(t.Context(), ten); err != nil || len(ex) != 1 || ex[0].Number != "200" {
		t.Fatalf("extensions %+v %v", ex, err)
	}
	params, _ := os.ReadFile(filepath.Join(dahdi, "genconf_parameters"))
	sys, _ := os.ReadFile(filepath.Join(dahdi, "system.conf"))
	if strings.Count(string(params), "echo_can") != 1 || !strings.Contains(string(params), "echo_can\toslec") ||
		!strings.Contains(string(sys), "hardhdlc=24") || strings.Contains(string(sys), "dchan=") {
		t.Fatalf("dahdi:\n%s\n%s", params, sys)
	}
	if len(ran) != 5 || ran[0] != "dahdi_scan " || ran[1] != "dahdi_genconf system" || ran[2] != "dahdi_cfg -vv" {
		t.Fatalf("ran %q", ran)
	}
}

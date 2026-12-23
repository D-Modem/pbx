package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/network"
)

// TestOnNetwork checks that a listen address moves to a network and
// keeps its port.
func TestOnNetwork(t *testing.T) {
	nets := network.Set{"mgmt": {Role: network.RoleManagement, Address: "10.0.0.5"}}
	for _, c := range []struct{ name, addr, want string }{
		{"", "", "127.0.0.1:8080"},
		{"", "0.0.0.0:9000", "0.0.0.0:9000"},
		{"mgmt", "", "10.0.0.5:8080"},
		{"mgmt", "127.0.0.1:9000", "10.0.0.5:9000"},
	} {
		got, err := onNetwork(nets, c.name, c.addr, "127.0.0.1:8080")
		if err != nil || got != c.want {
			t.Errorf("onNetwork(%q, %q) = %q, %v; want %q", c.name, c.addr, got, err, c.want)
		}
	}
	for _, c := range []struct{ name, addr string }{{"nope", ""}, {"mgmt", "no-port"}} {
		if _, err := onNetwork(nets, c.name, c.addr, "127.0.0.1:8080"); err == nil {
			t.Errorf("no error for %q %q", c.name, c.addr)
		}
	}
}

// TestNetworksExample reads the networks example and checks that each
// server names a network of the file.
func TestNetworksExample(t *testing.T) {
	cfg, err := readConfig("../../examples/dpbx-networks.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Networks.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Networks[cfg.Web.Network]; !ok {
		t.Errorf("web network %q", cfg.Web.Network)
	}
}

// TestNewToken checks that -new-token writes a token and its hash.
func TestNewToken(t *testing.T) {
	var b strings.Builder
	if err := newToken(&b); err != nil {
		t.Fatal(err)
	}
	var tok, hash string
	if _, err := fmt.Sscanf(b.String(), "token: %s\nhash:  %s\n", &tok, &hash); err != nil {
		t.Fatalf("%q: %v", b.String(), err)
	}
	if len(tok) != 43 || hash != api.HashToken(tok) {
		t.Fatalf("token %q hash %q", tok, hash)
	}
}

// TestAPIExample checks the "api" object of the networks example.
func TestAPIExample(t *testing.T) {
	cfg, err := readConfig("../../examples/dpbx-networks.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API == nil || cfg.API.Network != "mgmt" {
		t.Fatalf("api %+v", cfg.API)
	}
	if _, err := api.New(*cfg.API, api.Deps{}); err != nil {
		t.Fatal(err)
	}
}

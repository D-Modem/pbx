package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/D-Modem/pbx/service/ddns"
	"github.com/D-Modem/pbx/service/dnsprov"
	"github.com/D-Modem/pbx/system/network"
)

func TestOpenDNS(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if (&fileConfig{}).needsPublicIP() {
		t.Error("an empty configuration needs the public address")
	}
	auto := &fileConfig{SIP: json.RawMessage(`{"host": "auto"}`)}
	if w, u, err := auto.openDNS(log); err != nil || w == nil || u != nil {
		t.Errorf(`"host": "auto": %v %v %v`, w, u, err)
	}
	nets := &fileConfig{Networks: network.Set{"wan": {Role: network.RoleInternet, Address: "192.0.2.1", Public: "auto"}}}
	if !nets.needsPublicIP() {
		t.Error(`"public": "auto" does not need the public address`)
	}
	cfg := &fileConfig{DNS: &dnsConfig{
		Providers: dnsprov.Config{"cf": json.RawMessage(`{"type": "cloudflare", "token": "t"}`)},
		DDNS:      []ddns.Name{{Name: "pbx.example.net", Provider: "cf"}},
	}}
	if w, u, err := cfg.openDNS(log); err != nil || w == nil || u == nil {
		t.Errorf("ddns: %v %v %v", w, u, err)
	}
	cfg.DNS.DDNS[0].Provider = "none"
	if err := cfg.checkDNS(log); err == nil {
		t.Error("an unknown provider: no error")
	}
	bad := &fileConfig{DNS: &dnsConfig{Providers: dnsprov.Config{"x": json.RawMessage(`{"type": "nothing"}`)}}}
	if err := bad.checkDNS(log); err == nil {
		t.Error("an unknown provider type: no error")
	}
}

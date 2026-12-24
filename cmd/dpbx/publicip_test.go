package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/D-Modem/pbx/service/acme"
	"github.com/D-Modem/pbx/service/ddns"
	"github.com/D-Modem/pbx/service/dnsprov"
	"github.com/D-Modem/pbx/service/mdns"
	"github.com/D-Modem/pbx/service/sipdns"
	"github.com/D-Modem/pbx/system/network"
	"github.com/D-Modem/pbx/system/web"
)

func TestOpenDNS(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if (&fileConfig{}).needsPublicIP() {
		t.Error("an empty configuration needs the public address")
	}
	auto := &fileConfig{SIP: json.RawMessage(`{"host": "auto"}`)}
	if ns, err := auto.openNet(log); err != nil || ns.watcher == nil || ns.ddns != nil {
		t.Errorf(`"host": "auto": %+v %v`, ns, err)
	}
	nets := &fileConfig{Networks: network.Set{"wan": {Role: network.RoleInternet, Address: "192.0.2.1", Public: "auto"}}}
	if !nets.needsPublicIP() {
		t.Error(`"public": "auto" does not need the public address`)
	}
	cfg := &fileConfig{DNS: &dnsConfig{
		Providers: dnsprov.Config{"cf": json.RawMessage(`{"type": "cloudflare", "token": "t"}`)},
		DDNS:      []ddns.Name{{Name: "pbx.example.net", Provider: "cf"}},
	}}
	if ns, err := cfg.openNet(log); err != nil || ns.watcher == nil || ns.ddns == nil {
		t.Errorf("ddns: %+v %v", ns, err)
	}
	cfg.ACME = &acme.Config{Names: []string{"pbx.example.net"}, Challenge: "dns", DNSProvider: "cf", Dir: t.TempDir()}
	if ns, err := cfg.openNet(log); err != nil || ns.acme == nil || ns.getCertificate() == nil {
		t.Errorf("acme: %+v %v", ns, err)
	}
	cfg.ACME.DNSProvider = "none"
	if err := cfg.checkDNS(log); err == nil {
		t.Error("acme with an unknown provider: no error")
	}
	cfg.ACME = nil
	cfg.DNS.DDNS[0].Provider = "none"
	if err := cfg.checkDNS(log); err == nil {
		t.Error("an unknown provider: no error")
	}
	bad := &fileConfig{DNS: &dnsConfig{Providers: dnsprov.Config{"x": json.RawMessage(`{"type": "nothing"}`)}}}
	if err := bad.checkDNS(log); err == nil {
		t.Error("an unknown provider type: no error")
	}
}

// TestOpenSIPDNS checks the "sip" list of "dns" and the "mdns" object.
func TestOpenSIPDNS(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &fileConfig{SIP: json.RawMessage(`{"addr": "0.0.0.0:5070"}`), DNS: &dnsConfig{
		Providers: dnsprov.Config{"cf": json.RawMessage(`{"type": "cloudflare", "token": "t"}`)},
		SIP:       []sipdns.Domain{{Domain: "example.net", Host: "pbx.example.net", Provider: "cf"}},
	}, MDNS: &mdns.Config{Enabled: true}, Web: &web.Config{Addr: "0.0.0.0:8443", ACME: true}}
	ns, err := cfg.openNet(log)
	if err != nil || ns.sipdns == nil || ns.mdns == nil {
		t.Fatalf("%+v %v", ns, err)
	}
	got := cfg.mdnsServices()
	if len(got) != 2 || got[0].Port != 5070 || got[1].Type != "_https._tcp" || got[1].Port != 8443 {
		t.Errorf("mdns services %+v", got)
	}
	cfg.Web.Addr = "127.0.0.1:8080"
	if got := cfg.mdnsServices(); len(got) != 1 {
		t.Errorf("a loopback GUI is announced: %+v", got)
	}
	cfg.DNS.SIP[0].Provider = "none"
	if err := cfg.checkDNS(log); err == nil {
		t.Error("sip with an unknown provider: no error")
	}
}

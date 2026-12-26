package sip

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/internal/dnsclient"
)

// fakeDNS is a locator with fixed records. An SRV key is the full
// name, for example "_sip._udp.example.net".
type fakeDNS struct {
	naptr map[string][]dnsclient.NAPTR
	srv   map[string][]*net.SRV
	a     map[string][]netip.Addr
}

// errNoRecord is the error of fakeDNS for a name with no records.
var errNoRecord = errors.New("no such host")

func (f fakeDNS) LookupNAPTR(_ context.Context, name string) ([]dnsclient.NAPTR, error) {
	if r, ok := f.naptr[name]; ok {
		return r, nil
	}
	return nil, dnsclient.ErrNotFound
}

func (f fakeDNS) LookupSRV(_ context.Context, service, proto, name string) (string, []*net.SRV, error) {
	if service != "" {
		name = "_" + service + "._" + proto + "." + name
	}
	if r, ok := f.srv[name]; ok {
		return name, r, nil
	}
	return "", nil, errNoRecord
}

func (f fakeDNS) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if r, ok := f.a[host]; ok {
		return r, nil
	}
	return nil, errNoRecord
}

// carrier is the DNS of a provider with NAPTR, SRV and A records.
var carrier = fakeDNS{
	naptr: map[string][]dnsclient.NAPTR{
		"carrier.example": {
			{Order: 10, Preference: 10, Flags: "s", Service: "SIPS+D2T", Replacement: "_sips._tcp.carrier.example"},
			{Order: 20, Preference: 10, Flags: "s", Service: "SIP+D2U", Replacement: "_sip._udp.carrier.example"},
		},
		"udponly.example": {
			{Order: 10, Preference: 10, Flags: "s", Service: "SIP+D2X", Replacement: "_sip._x.udponly.example"},
			{Order: 20, Preference: 10, Flags: "s", Service: "SIP+D2U", Replacement: "_sip._udp.udponly.example"},
		},
	},
	srv: map[string][]*net.SRV{
		"_sips._tcp.carrier.example": {{Target: "tls1.carrier.example.", Port: 5061}},
		"_sip._udp.carrier.example":  {{Target: "sbc1.carrier.example.", Port: 5070}, {Target: "sbc2.carrier.example.", Port: 5080}},
		"_sip._udp.udponly.example":  {{Target: "sbc1.carrier.example.", Port: 5060}},
		"_sip._tcp.srvonly.example":  {{Target: ".", Port: 0}, {Target: "sbc2.carrier.example.", Port: 5090}},
	},
	a: map[string][]netip.Addr{
		"tls1.carrier.example": {netip.MustParseAddr("192.0.2.1")},
		"sbc1.carrier.example": {netip.MustParseAddr("192.0.2.2")},
		"sbc2.carrier.example": {netip.MustParseAddr("192.0.2.3"), netip.MustParseAddr("2001:db8::3")},
		"carrier.example":      {netip.MustParseAddr("192.0.2.9")},
		"plain.example":        {netip.MustParseAddr("192.0.2.8")},
	},
}

func TestLocate(t *testing.T) {
	s := func(tr, ap string) server { return server{transport: tr, addr: netip.MustParseAddrPort(ap)} }
	for _, c := range []struct {
		host, transport string
		port            int
		want            []server
	}{
		// An IP address needs no DNS.
		{"192.0.2.50", "", 0, []server{s("udp", "192.0.2.50:5060")}},
		{"192.0.2.50", "tls", 0, []server{s("tls", "192.0.2.50:5061")}},
		// A port: only A records, and no SRV records.
		{"carrier.example", "udp", 5099, []server{s("udp", "192.0.2.9:5099")}},
		// NAPTR selects TLS first.
		{"carrier.example", "", 0, []server{s("tls", "192.0.2.1:5061")}},
		// A fixed transport: the SRV records of that transport.
		{"carrier.example", "udp", 0, []server{s("udp", "192.0.2.2:5070"), s("udp", "192.0.2.3:5080"), s("udp", "[2001:db8::3]:5080")}},
		// A NAPTR service that D-PBX does not know is skipped.
		{"udponly.example", "", 0, []server{s("udp", "192.0.2.2:5060")}},
		// No NAPTR: the SRV records in the order udp, tcp, tls. The
		// target "." is skipped.
		{"srvonly.example", "", 0, []server{s("tcp", "192.0.2.3:5090"), s("tcp", "[2001:db8::3]:5090")}},
		// No SRV: the A records at the default port.
		{"plain.example", "", 0, []server{s("udp", "192.0.2.8:5060")}},
		{"plain.example", "tls", 0, []server{s("tls", "192.0.2.8:5061")}},
	} {
		got, err := locate(context.Background(), carrier, c.host, c.port, c.transport)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("locate(%s, %d, %q) = %v, %v; want %v", c.host, c.port, c.transport, got, err, c.want)
		}
	}
	if _, err := locate(context.Background(), carrier, "none.example", 0, ""); err == nil {
		t.Error("locate of a missing host: no error")
	}
}

func TestTrunkHops(t *testing.T) {
	tr, err := newTrunk("c", TrunkConfig{Host: "carrier.example", Transport: "auto"}, carrier)
	if err != nil {
		t.Fatal(err)
	}
	if tr.cfg.Transport != "tls" || tr.uri("1").UriParams.GetOr("transport", "") != "tls" {
		t.Errorf("auto transport %q, want tls", tr.cfg.Transport)
	}

	tr, err = newTrunk("u", TrunkConfig{Host: "carrier.example"}, carrier)
	if err != nil {
		t.Fatal(err)
	}
	first := netip.MustParseAddrPort("192.0.2.2:5070")
	if got := tr.hops.current(); got != first {
		t.Fatalf("current %v, want %v", got, first)
	}
	// Calls come from each server; another port is not the provider.
	if !tr.matches(netip.MustParseAddrPort("192.0.2.3:5080")) || tr.matches(netip.MustParseAddrPort("192.0.2.3:5060")) {
		t.Error("the match is not the servers of the SRV records")
	}
	// A failure moves to the next server, and then back to the first.
	if !tr.hops.failed(first) || tr.hops.current() != netip.MustParseAddrPort("192.0.2.3:5080") {
		t.Errorf("after a failure: %v", tr.hops.current())
	}
	tr.hops.failed(netip.MustParseAddrPort("192.0.2.3:5080"))
	tr.hops.failed(netip.MustParseAddrPort("[2001:db8::3]:5080"))
	if tr.hops.current() != first {
		t.Errorf("after all failed: %v, want the first", tr.hops.current())
	}
	// A failure of a server that is not current changes nothing.
	tr.hops.failed(netip.MustParseAddrPort("192.0.2.3:5080"))
	if tr.hops.current() != first {
		t.Error("an old failure moved the current server")
	}

	// With a proxy, requests go to the proxy, and calls can also come
	// from the provider host.
	tr, err = newTrunk("p", TrunkConfig{Host: "plain.example", Proxy: "carrier.example"}, carrier)
	if err != nil {
		t.Fatal(err)
	}
	if tr.hops.current() != first || !tr.matches(netip.MustParseAddrPort("192.0.2.8:5060")) {
		t.Errorf("proxy: current %v", tr.hops.current())
	}

	// A host that DNS does not know: no server, and sipgo looks it up.
	tr, err = newTrunk("n", TrunkConfig{Host: "none.example"}, carrier)
	if err != nil || tr.hops.current().IsValid() || tr.hops.failed(netip.AddrPort{}) {
		t.Errorf("no DNS: %v, %v", err, tr.hops.current())
	}
}

package network

import (
	"net"
	"net/netip"
	"strings"
	"testing"
)

// fakeInterfaces replaces interfaceAddrs for a test.
func fakeInterfaces(t *testing.T, m map[string][]string) {
	old := interfaceAddrs
	t.Cleanup(func() { interfaceAddrs = old })
	interfaceAddrs = func(name string) ([]net.Addr, error) {
		cidrs, ok := m[name]
		if !ok {
			return nil, &net.OpError{Op: "route", Err: net.UnknownNetworkError(name)}
		}
		var out []net.Addr
		for _, c := range cidrs {
			ip, ipn, err := net.ParseCIDR(c)
			if err != nil {
				t.Fatal(err)
			}
			ipn.IP = ip
			out = append(out, ipn)
		}
		return out, nil
	}
}

func TestValidate(t *testing.T) {
	good := Set{
		"mgmt":  {Role: RoleManagement, Interface: "eth0.10", VLAN: 10},
		"voice": {Role: RoleVoice, Address: "10.20.0.1", VLAN: 20},
		"wan":   {Role: RoleInternet, Interface: "eth1", Public: "203.0.113.7"},
	}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := Set{
		"a": {Role: "lan", Interface: "eth0"},
		"b": {Role: RoleVoice},
		"c": {Role: RoleVoice, Interface: "x", Address: "10.0.0.1"},
		"d": {Role: RoleVoice, Address: "nope"},
		"e": {Role: RoleVoice, Address: "10.0.0.2", VLAN: 4095},
		"f": {Role: RoleVoice, Address: "10.0.0.2"},
	}
	err := bad.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"networks.a: role", "networks.b: set one", "networks.c: set one", "networks.d: address", "networks.e: vlan", "networks.f: same 10.0.0.2 as networks.e"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q has no %q", err, want)
		}
	}
}

func TestAddr(t *testing.T) {
	fakeInterfaces(t, map[string][]string{
		"eth0.20": {"fe80::1/64", "2001:db8::5/64", "10.20.0.5/24"},
		"eth6":    {"fe80::1/64", "2001:db8::6/64"},
		"empty":   nil,
	})
	s := Set{
		"voice": {Role: RoleVoice, Interface: "eth0.20"},
		"v6":    {Role: RoleVoice, Interface: "eth6"},
		"fixed": {Role: RoleInternet, Address: "192.0.2.1", Public: "203.0.113.7"},
		"none":  {Role: RoleVoice, Interface: "empty"},
		"gone":  {Role: RoleVoice, Interface: "missing"},
	}
	for name, want := range map[string]string{"voice": "10.20.0.5", "v6": "2001:db8::6", "fixed": "192.0.2.1"} {
		if a, err := s.Addr(name); err != nil || a.String() != want {
			t.Errorf("Addr(%s) = %v, %v; want %s", name, a, err, want)
		}
	}
	for _, name := range []string{"none", "gone", "unknown"} {
		if _, err := s.Addr(name); err == nil {
			t.Errorf("Addr(%s): no error", name)
		}
	}
	if a, _ := s.Advertise("fixed"); a.String() != "203.0.113.7" {
		t.Errorf("Advertise(fixed) = %v", a)
	}
	if a, _ := s.Advertise("voice"); a.String() != "10.20.0.5" {
		t.Errorf("Advertise(voice) = %v", a)
	}
	if l, _ := s.Listen("voice", 8088); l != "10.20.0.5:8088" {
		t.Errorf("Listen(voice) = %s", l)
	}
	if l, _ := s.Listen("", 69); l != ":69" {
		t.Errorf("Listen() = %s", l)
	}
	if s.Of(netip.MustParseAddr("10.20.0.5")) != "voice" || s.Of(netip.MustParseAddr("10.9.9.9")) != "" {
		t.Error("Of")
	}
	if s.First(RoleVoice) != "gone" || s.First(RoleManagement) != "" {
		t.Errorf("First = %q, %q", s.First(RoleVoice), s.First(RoleManagement))
	}
}

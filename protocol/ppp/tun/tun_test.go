//go:build linux

package tun

import (
	"net"
	"net/netip"
	"os"
	"testing"
)

// TestOpen makes an interface and checks its addresses. It needs root
// and /dev/net/tun.
func TestOpen(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	if _, err := os.Stat("/dev/net/tun"); err != nil {
		t.Skip("no /dev/net/tun")
	}
	d, err := Open(Config{Local: netip.MustParseAddr("10.78.0.1"), Remote: netip.MustParseAddr("10.78.0.2"), MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ifi, err := net.InterfaceByName(d.Name())
	if err != nil {
		t.Fatal(err)
	}
	if ifi.MTU != 1400 || ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagPointToPoint == 0 {
		t.Errorf("%s: MTU %d flags %v", d.Name(), ifi.MTU, ifi.Flags)
	}
	// The kernel can add an IPv6 link-local address, so look only at IPv4.
	addrs, _ := ifi.Addrs()
	var v4 []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			v4 = append(v4, a.String())
		}
	}
	if len(v4) != 1 || v4[0] != "10.78.0.1/32" {
		t.Errorf("IPv4 addresses %v, want 10.78.0.1/32", v4)
	}
}

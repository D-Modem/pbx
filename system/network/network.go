// Package network is the "networks" object of the D-PBX configuration:
// the named networks (usually VLANs) that D-PBX binds to. The
// management, voice and internet traffic can each have their own
// network. The operating system makes the VLAN interfaces; D-PBX only
// binds to their addresses.
package network

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
)

// The roles of a network.
const (
	RoleManagement = "management" // the web GUI, SSH to devices, the device web pages
	RoleVoice      = "voice"      // SIP and RTP of phones and ATAs, provisioning
	RoleInternet   = "internet"   // SIP trunks
)

// Network is one entry of the "networks" object.
type Network struct {
	Role      string `json:"role"`      // RoleManagement, RoleVoice or RoleInternet
	Interface string `json:"interface"` // the interface, for example "eth0.20"; or set Address
	Address   string `json:"address"`   // the local IP address; used when Interface is empty
	VLAN      int    `json:"vlan"`      // the 802.1Q tag for device templates; 0 for untagged
	Public    string `json:"public"`    // the address for Contact and SDP behind NAT; PublicAuto; empty for Addr
}

// PublicAuto is the Public value that follows the public address that
// the "public_ip" service finds.
const PublicAuto = "auto"

// Set is the "networks" object: networks by name.
type Set map[string]Network

// interfaceAddrs returns the addresses of an interface. Tests replace it.
var interfaceAddrs = func(name string) ([]net.Addr, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	return ifc.Addrs()
}

// Validate checks each network: a known role, one of Interface and
// Address, a VLAN tag in 0 to 4094, and IP addresses that parse.
func (s Set) Validate() error {
	var errs []error
	seen := make(map[string]string) // "if:eth0" or "ip:10.0.0.1" to the first network name
	for _, name := range s.Names() {
		n := s[name]
		for _, key := range []string{"if:" + n.Interface, "ip:" + n.Address} {
			if len(key) == 3 {
				continue
			}
			if other, dup := seen[key]; dup {
				errs = append(errs, fmt.Errorf("networks.%s: same %s as networks.%s", name, key[3:], other))
			}
			seen[key] = name
		}
		switch n.Role {
		case RoleManagement, RoleVoice, RoleInternet:
		default:
			errs = append(errs, fmt.Errorf("networks.%s: role %q is not management, voice or internet", name, n.Role))
		}
		if (n.Interface == "") == (n.Address == "") {
			errs = append(errs, fmt.Errorf("networks.%s: set one of interface and address", name))
		}
		if n.Address != "" {
			if _, err := netip.ParseAddr(n.Address); err != nil {
				errs = append(errs, fmt.Errorf("networks.%s: address: %w", name, err))
			}
		}
		if n.Public != "" && n.Public != PublicAuto {
			if _, err := netip.ParseAddr(n.Public); err != nil {
				errs = append(errs, fmt.Errorf("networks.%s: public: %w", name, err))
			}
		}
		if n.VLAN < 0 || n.VLAN > 4094 {
			errs = append(errs, fmt.Errorf("networks.%s: vlan %d is not 0 to 4094", name, n.VLAN))
		}
	}
	return errors.Join(errs...)
}

// Names returns the network names in sorted order.
func (s Set) Names() []string {
	out := make([]string, 0, len(s))
	for name := range s {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// First returns the name of the first network (in name order) with a
// role, or "" if no network has it.
func (s Set) First(role string) string {
	for _, name := range s.Names() {
		if s[name].Role == role {
			return name
		}
	}
	return ""
}

// Addr returns the local address of a network: Address, or the first
// IPv4 address of Interface (the first IPv6 address if it has no IPv4).
//
//   - name: the network name.
func (s Set) Addr(name string) (netip.Addr, error) {
	n, ok := s[name]
	if !ok {
		return netip.Addr{}, fmt.Errorf("network: no network %q", name)
	}
	if n.Address != "" {
		return netip.ParseAddr(n.Address)
	}
	addrs, err := interfaceAddrs(n.Interface)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("network %s: %w", name, err)
	}
	var v6 netip.Addr
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipn.IP)
		if !ok || ip.IsLinkLocalUnicast() {
			continue
		}
		if ip = ip.Unmap(); ip.Is4() {
			return ip, nil
		}
		if !v6.IsValid() {
			v6 = ip
		}
	}
	if v6.IsValid() {
		return v6, nil
	}
	return netip.Addr{}, fmt.Errorf("network %s: interface %s has no address", name, n.Interface)
}

// Of returns the name of the network whose local address is addr, or
// "" if none. A listener uses it to find the network of a request from
// the local address of its socket.
//
//   - addr: a local address.
func (s Set) Of(addr netip.Addr) string {
	addr = addr.Unmap()
	for _, name := range s.Names() {
		if a, err := s.Addr(name); err == nil && a == addr {
			return name
		}
	}
	return ""
}

// Advertise returns the address that peers on a network use: Public,
// or Addr.
//
//   - name: the network name.
func (s Set) Advertise(name string) (netip.Addr, error) {
	if n, ok := s[name]; ok && n.Public != "" && n.Public != PublicAuto {
		return netip.ParseAddr(n.Public)
	}
	return s.Addr(name)
}

// PublicAuto tells if the public address of a network is PublicAuto.
// Then Advertise gives the local address, and the user of the network
// must follow the public address.
func (s Set) PublicAuto(name string) bool {
	n, ok := s[name]
	return ok && n.Public == PublicAuto
}

// Listen returns "address:port" on a network, for net.Listen. An empty
// name gives all addresses (":port"), so that a configuration with no
// networks works as before.
//
//   - name: the network name, or "".
//   - port: the port.
func (s Set) Listen(name string, port uint16) (string, error) {
	if name == "" {
		return fmt.Sprintf(":%d", port), nil
	}
	a, err := s.Addr(name)
	if err != nil {
		return "", err
	}
	return netip.AddrPortFrom(a, port).String(), nil
}

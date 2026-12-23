package provision

import (
	"net"
	"slices"
	"strconv"

	"github.com/D-Modem/pbx/system/store"
)

// This file has the methods that the web GUI uses (package web).

// Profiles returns the manifests of the profiles that devices can use,
// sorted by name.
func (s *Server) Profiles() []Manifest {
	names := s.catalog.Names()
	out := make([]Manifest, 0, len(names))
	for _, n := range names {
		out = append(out, s.catalog.Profile(n).Manifest)
	}
	return out
}

// URLs returns the provisioning URLs of a device, one for each transport
// of its profile that the server has. Put one in DHCP option 66 or in
// the provisioning page of the device. It returns nil for an unknown
// profile.
//
//   - dev: the device; the URLs have its token.
func (s *Server) URLs(dev store.Device) []string {
	p := s.catalog.Profile(dev.Profile)
	if p == nil {
		return nil
	}
	a := s.opt.Addresses
	var out []string
	for _, scheme := range p.Transports {
		switch port, ok := a.ports[scheme]; {
		case ok:
			out = append(out, scheme+"://"+net.JoinHostPort(a.SIPHost, strconv.Itoa(int(port)))+"/p/"+dev.Token+"/")
		case scheme == "tftp" && s.opt.TFTPPort != 0:
			// TFTP has no token: the device is found by its MAC address
			// or its source address.
			host := a.SIPHost
			if s.opt.TFTPPort != 69 {
				host = net.JoinHostPort(host, strconv.Itoa(int(s.opt.TFTPPort)))
			}
			out = append(out, "tftp://"+host+"/")
		}
	}
	return slices.Clip(out)
}

// CanResync tells if the profile of a device has a resync method that
// D-PBX can start now.
func (s *Server) CanResync(dev store.Device) bool {
	p := s.catalog.Profile(dev.Profile)
	if p == nil {
		return false
	}
	_, ok := resyncers[p.Resync.Method]
	return ok
}

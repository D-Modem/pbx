package core

import (
	"net/netip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// SetSites sets the bandwidth budget of the sites (call admission
// control). Call it before the modules load.
//
//   - a: the sites; nil for none.
func (s *Switch) SetSites(a module.Admission) {
	if a == nil {
		s.sites.Store(nil)
		return
	}
	s.sites.Store(&a)
}

// Site returns the site of a phone (module.Admission); "" for the main
// site or with no sites.
func (h *host) Site(user string, addr netip.Addr) string {
	if p := h.sw.sites.Load(); p != nil {
		return (*p).Site(user, addr)
	}
	return ""
}

// Admit takes the bandwidth of one leg at a site (module.Admission).
// With no sites, every leg passes with no limit.
func (h *host) Admit(site string, offered []media.Format) (module.Grant, error) {
	if p := h.sw.sites.Load(); p != nil {
		return (*p).Admit(site, offered)
	}
	return module.Grant{}, nil
}

// OverLimit returns the target for a call over the limit of its site
// (module.Admission); "" for none.
func (h *host) OverLimit(site string) string {
	if p := h.sw.sites.Load(); p != nil {
		return (*p).OverLimit(site)
	}
	return ""
}

package core

import "github.com/D-Modem/pbx/system/network"

// SetNetworks sets the named networks that the modules bind to. Call it
// before the modules load.
//
//   - n: the networks; nil for none.
func (s *Switch) SetNetworks(n network.Set) { s.networks.Store(&n) }

// Networks returns the named networks (module.Networks).
func (h *host) Networks() network.Set {
	if p := h.sw.networks.Load(); p != nil {
		return *p
	}
	return nil
}

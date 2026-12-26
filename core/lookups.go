package core

import (
	"context"

	"github.com/D-Modem/pbx/module"
)

// SetLookups sets the named lookup sources that the host gives to the
// apps and the scripts (module.Lookups). nil turns them off.
func (s *Switch) SetLookups(l module.Lookups) {
	if l == nil {
		s.lookups.Store(nil)
		return
	}
	s.lookups.Store(&l)
}

// Lookup reads a record of a named source (module.Lookups). With no
// sources, it returns module.ErrNoLookups.
func (h *host) Lookup(ctx context.Context, source, key string) (map[string]string, error) {
	l := h.sw.lookups.Load()
	if l == nil {
		return nil, module.ErrNoLookups
	}
	return (*l).Lookup(ctx, source, key)
}

// Store writes a record to a named source (module.Lookups). With no
// sources, it returns module.ErrNoLookups.
func (h *host) Store(ctx context.Context, source string, record map[string]string) error {
	l := h.sw.lookups.Load()
	if l == nil {
		return module.ErrNoLookups
	}
	return (*l).Store(ctx, source, record)
}

var _ module.Lookups = (*host)(nil)

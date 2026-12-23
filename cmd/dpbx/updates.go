package main

import (
	"log/slog"

	"github.com/D-Modem/pbx/system/updates"
)

// newUpdater returns the checker of system updates, with the package
// manager of the "updates" object or the first one that the system
// has. With no package manager, it returns nil.
//
//   - cfg: the configuration.
//   - log: the logger.
func newUpdater(cfg *fileConfig, log *slog.Logger) *updates.Checker {
	var c updates.Config
	if cfg.Updates != nil {
		c = *cfg.Updates
	}
	mgr, ok := updates.Detect()
	if c.Manager != "" {
		mgr, ok = updates.Lookup(c.Manager)
	}
	if !ok {
		if c.Manager != "" {
			log.Warn("dpbx: unknown package manager", "manager", c.Manager)
		}
		return nil
	}
	return updates.New(c, mgr, nil, log)
}

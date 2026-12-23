//go:build !linux

package sandbox

import (
	"log/slog"
	"os/exec"
)

// setup has no limits on this system: only the private temporary
// folder.
func setup(limits map[string]Limits, log *slog.Logger) *box {
	log.Info("sandbox: this system has no cgroups and no namespaces; the helpers get only a private temporary folder")
	return &box{limits: limits}
}

// apply changes nothing on this system.
func (b *box) apply(cmd *exec.Cmd, profile string, l Limits) func() { return func() {} }

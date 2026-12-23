package cluster

import (
	"context"
	"os"
	"os/exec"
	"time"

	"github.com/D-Modem/pbx/system/sandbox"
)

// hookTimeout is the longest time that a role command can run.
const hookTimeout = 30 * time.Second

// hook runs the command of a role, if the configuration has one. The
// command gets DPBX_NODE (the name of this node) and DPBX_ROLE
// ("active" or "standby") in its environment. A failure goes to the
// log; the role changes all the same.
//
//   - active: the new role.
func (n *Node) hook(active bool) {
	argv, role := n.cfg.OnStandby, "standby"
	if active {
		argv, role = n.cfg.OnActive, "active"
	}
	if len(argv) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "DPBX_NODE="+n.cfg.Node, "DPBX_ROLE="+role)
	defer sandbox.Apply(cmd, sandbox.Script)()
	if out, err := cmd.CombinedOutput(); err != nil {
		n.log.Error("cluster: role command failed", "role", role, "err", err, "output", string(out))
	}
}

package dial

import (
	"fmt"
	"slices"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// ExecConfig is the filter of one executive: the calls to the
// executive ring the assistant.
type ExecConfig struct {
	// Assistant is the dial target of the assistant, for example
	// "sip:202".
	Assistant string `json:"assistant"`
	// Allow are the callers that ring the executive: local users, and
	// outside numbers of 7 digits or more, which match on their last 10
	// digits.
	Allow []string `json:"allow"`
}

// checkExecutives refuses an executive with no assistant, and an
// assistant that is the executive or another executive.
//
//   - m: the executives by user.
//   - localUser: returns the local user of a target.
func checkExecutives(m map[string]ExecConfig, localUser func(string) string) error {
	for exec, c := range m {
		if c.Assistant == "" {
			return fmt.Errorf("executive %s: no assistant", exec)
		}
		a := localUser(c.Assistant)
		if a == exec {
			return fmt.Errorf("executive %s: the assistant is the executive", exec)
		}
		if _, ok := m[a]; ok {
			return fmt.Errorf("executive %s: the assistant %s is an executive", exec, a)
		}
	}
	return nil
}

// filtered returns the target that rings in place of a local user: the
// assistant, if the user is an executive with the filter on and the
// caller is not in the allow list. Else it returns the target.
//
//   - t: the target; u: its local user, or "".
//   - f: the settings of u.
//   - caller: the caller.
//   - opts: "nofilter" rings the executive (a transfer from the
//     assistant).
func (a *App) filtered(t, u string, f module.UserFeatures, caller guard.Caller, opts options) string {
	c, ok := a.cfg.Executives[u]
	if !ok || u == "" || f.FilterOff || opts.nofilter {
		return t
	}
	if caller.Authenticated && caller.Trunk == "" && (caller.User == u || a.localUser(c.Assistant) == caller.User) {
		return t // the executive and the assistant
	}
	local := caller.Authenticated && caller.Trunk == ""
	if local && slices.Contains(c.Allow, caller.User) {
		return t
	}
	// A number of 7 digits or more matches as the block list does. A
	// short entry is a local user only, so that an outside caller ID
	// such as "201" does not pass.
	for _, n := range c.Allow {
		if !local && digitCount(n) >= 7 && (module.UserFeatures{Blocked: []string{n}}).Blocks(caller.User) {
			return t
		}
	}
	a.log.Info(a.info.ID+": the call rings the assistant", "executive", u, "assistant", c.Assistant, "caller", caller.User)
	return c.Assistant
}

// digitCount returns the number of digits in a string.
func digitCount(s string) int {
	n := 0
	for i := range len(s) {
		if s[i] >= '0' && s[i] <= '9' {
			n++
		}
	}
	return n
}

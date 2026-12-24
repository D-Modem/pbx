package dial

import (
	"context"
	"sync"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// The values of options.privacy.
const (
	privacyUser = iota // the setting of the caller (HideCallerID)
	privacyHide        // option "hide": no caller ID
	privacyShow        // option "show": the caller ID
)

// hides tells if a call hides the caller ID. The choice of this call
// comes first: the notes of the route (feature codes *67 and *82),
// then the option of the route. Without a choice, the setting of the
// caller applies.
//
//   - caller: the caller.
//   - opts: the options of the route.
func (a *App) hides(ctx context.Context, caller guard.Caller, opts options) bool {
	if hide, set := module.NotesFrom(ctx).Privacy(); set {
		return hide
	}
	switch opts.privacy {
	case privacyHide:
		return true
	case privacyShow:
		return false
	}
	return caller.Authenticated && caller.Trunk == "" && a.userFeatures(ctx, caller.User).HideCallerID
}

// refuses tells if the settings of a user refuse a caller: the caller
// is on the block list of the user, or the caller has no caller ID and
// the user rejects anonymous calls. A user that logged in is never
// anonymous.
//
//   - f: the settings of the called user.
//   - caller: the caller.
func refuses(f module.UserFeatures, caller guard.Caller) bool {
	if f.Blocks(caller.User) {
		return true
	}
	return f.RejectAnonymous && !caller.Authenticated && module.Anonymous(caller.User)
}

// noWait holds the users that turned off call waiting for the call that
// they make now (feature code *70). The dial apps share it, so that a
// call of one app sees the call of another.
var noWait = struct {
	mu    sync.Mutex
	users map[string]int // the user to the number of such calls
}{users: make(map[string]int)}

// holdNoWait turns call waiting off for a user until done.
//
//   - user: the caller.
func holdNoWait(user string) (done func()) {
	noWait.mu.Lock()
	noWait.users[user]++
	noWait.mu.Unlock()
	return func() {
		noWait.mu.Lock()
		defer noWait.mu.Unlock()
		if noWait.users[user]--; noWait.users[user] <= 0 {
			delete(noWait.users, user)
		}
	}
}

// waitingOff tells if a user is busy for a new call because call
// waiting is off and the user is in a call. With no line state, the
// user is never busy.
//
//   - user: the called user.
//   - f: the settings of the user.
func (a *App) waitingOff(user string, f module.UserFeatures) bool {
	noWait.mu.Lock()
	off := f.CallWaitingOff || noWait.users[user] > 0
	noWait.mu.Unlock()
	if !off {
		return false
	}
	ls, ok := a.sw.(module.LineState)
	return ok && ls.InCall(user)
}

// followMeTargets removes the targets that are not local users from a
// hunt list when its owner turned follow-me off (feature code *21). The
// owner is the first local user of the list. Steps with no target left
// go away.
//
//   - steps: the steps of the hunt list.
func (a *App) followMeTargets(ctx context.Context, steps [][]string) [][]string {
	owner := ""
	for _, step := range steps {
		for _, t := range step {
			if owner = a.localUser(t); owner != "" {
				break
			}
		}
		if owner != "" {
			break
		}
	}
	if owner == "" || !a.userFeatures(ctx, owner).FollowMeOff {
		return steps
	}
	var kept [][]string
	for _, step := range steps {
		var local []string
		for _, t := range step {
			if a.localUser(t) != "" {
				local = append(local, t)
			}
		}
		if len(local) > 0 {
			kept = append(kept, local)
		}
	}
	return kept
}

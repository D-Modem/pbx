package dial

import (
	"context"
	"strings"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// localUser returns the user of a target that rings a registered
// phone, for example "201" for "sip:201" or "201@acme" for a user of a
// tenant, or "" for a trunk target or another channel. The channel
// decides through the core; with no such core, "sip:user" with no "@"
// is a local user.
func (a *App) localUser(target string) string {
	if lu, ok := a.sw.(module.LocalUsers); ok {
		u, _ := lu.LocalUser(target)
		return u
	}
	u, ok := strings.CutPrefix(target, "sip:")
	if !ok || strings.Contains(u, "@") {
		return ""
	}
	return u
}

// userFeatures returns the settings of a user. With no settings store,
// no user, or an error, the user has no settings: the call rings.
func (a *App) userFeatures(ctx context.Context, user string) module.UserFeatures {
	if a.features == nil || user == "" {
		return module.UserFeatures{}
	}
	f, err := a.features.UserFeatures(ctx, user)
	if err != nil {
		a.log.Warn("dial: user features", "user", user, "err", err)
	}
	return f
}

// forward sends a call to the forward number of a user. The number
// goes through the local context, as if the user dialled it, so that
// the routes and the toll fraud policy of the user apply. The far end
// sees the user as the caller, because most trunks accept only their
// own numbers. The caller tells that the user forwarded the call, so
// that a tie line can send the diversion. The dialplan stops a loop of
// forwards after some jumps.
//
//   - user: the user that forwards.
//   - number: the forward number.
//   - reason: guard.DivertUnconditional, DivertBusy or DivertNoAnswer.
func forward(call module.Call, user, number, reason string) error {
	return &module.Goto{
		Context: core.ContextLocal,
		Exten:   number,
		Caller:  &guard.Caller{Authenticated: true, User: user, Name: call.Caller().Name, Diverted: user, DivertReason: reason},
	}
}

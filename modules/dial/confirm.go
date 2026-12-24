package dial

import (
	"context"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// The legs that must accept a call with a key (option "confirm").
const (
	confirmNone  = 0
	confirmTrunk = 1 // the legs to targets that are not local users, for example a mobile
	confirmAll   = 2 // all legs
)

// The text and the limits of the call acceptance.
const (
	confirmText  = "You have a call. Press 1 to accept it."
	confirmKey   = '1'
	confirmTries = 2 // how many times the leg hears the text
)

// confirmWait is the time for the key after the text. Tests change it.
var confirmWait = 10 * time.Second

// parseConfirm reads the value of the option "confirm": "" for the
// legs that are not local users, "all" for all legs.
func parseConfirm(v string) int {
	if strings.EqualFold(v, "all") {
		return confirmAll
	}
	return confirmTrunk
}

// needsConfirm tells if the leg to a target must accept the call.
func (a *App) needsConfirm(target string, opts options) bool {
	switch opts.confirm {
	case confirmAll:
		return true
	case confirmTrunk:
		return a.localUser(target) == ""
	}
	return false
}

// confirm asks the person on an answered leg to accept the call with a
// key. Voicemail of a mobile, or a person that does not want the call,
// does not press the key. It tells if the person accepted; the caller
// hangs up the leg if not.
//
//   - ctx: ends when another leg takes the call, or the caller hangs
//     up.
func (a *App) confirm(ctx context.Context, leg module.Leg) bool {
	ep := leg.Media()
	keys := dtmf.NewReader(ctx, ep)
	defer keys.Stop() // the bridge reads the media next
	src := tone.Beep.Source()
	if a.speaker != nil {
		if s, err := prompt.SpeakOrBeep(ctx, a.speaker, confirmText, a.log); err == nil {
			src = s
		}
	}
	player := tone.NewPlayer(ep)
	for range confirmTries {
		if err := player.Play(ctx, src, 0); err != nil {
			return false
		}
		k, err := keys.Next(ctx, confirmWait)
		if err == nil && k == confirmKey {
			return true
		}
		if err != nil && err != dtmf.ErrTimeout {
			return false
		}
	}
	return false
}

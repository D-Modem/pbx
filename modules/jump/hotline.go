package jump

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// hotlineInfo is the registry entry of app.hotline.
var hotlineInfo = module.Info{ID: "app.hotline", New: func() module.Module { return new(Hotline) }}

func init() { module.Register(hotlineInfo) }

// The key limits of a warm line.
const (
	warmMax     = 32              // the most digits of a number
	warmBetween = 4 * time.Second // the time for each next digit
)

// Hotline is app.hotline: a hotline or a warm line. It has no
// configuration.
type Hotline struct{}

// ModuleInfo returns the registry entry of the module.
func (*Hotline) ModuleInfo() module.Info { return hotlineInfo }

// Run sends the call to a fixed number. A hotline (no delay) goes there
// at once. A warm line gives dial tone for the delay: if the caller
// keys a number in that time, the call goes to that number in the same
// context, else to the fixed number.
//
//   - args: args[0] is the fixed number. "delay=N" gives the delay in
//     seconds; default 0. "context=NAME" gives the context of the fixed
//     number; default the context of the caller.
func (*Hotline) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return errors.New("app.hotline: no number")
	}
	target := &module.Goto{Exten: args[0]}
	var delay time.Duration
	for _, a := range args[1:] {
		k, v, _ := strings.Cut(a, "=")
		switch k {
		case "delay":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 60 {
				return errors.New("app.hotline: delay must be 0 to 60 seconds")
			}
			delay = time.Duration(n) * time.Second
		case "context":
			target.Context = v
		default:
			return errors.New("app.hotline: unknown option " + a)
		}
	}
	if delay == 0 {
		return target
	}
	number, err := warmKeys(ctx, call, delay)
	if err != nil {
		return err
	}
	if number == "" {
		return target
	}
	return &module.Goto{Exten: number}
}

// warmKeys gives dial tone for the delay and returns the number that
// the caller keys, or "" if the caller keys nothing in that time.
//
//   - delay: the time of the dial tone.
func warmKeys(ctx context.Context, call module.Call, delay time.Duration) (string, error) {
	if err := call.Answer(ctx); err != nil {
		return "", err
	}
	ep := call.Media()
	keys := dtmf.NewReader(ctx, ep)
	defer keys.Stop()
	dial := tone.Dial
	dial.On, dial.Count = delay, 1
	got, err := prompt.Ask(ctx, tone.NewPlayer(ep), keys, dial.Source(),
		prompt.Entry{Max: warmMax, End: '#', Wait: 100 * time.Millisecond, Between: warmBetween})
	if errors.Is(err, dtmf.ErrTimeout) {
		err = nil
	}
	return got, err
}

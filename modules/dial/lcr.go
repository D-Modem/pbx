package dial

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/lcr"
)

// The registry entry of app.lcr. init sets it, because New refers to
// it.
var lcrInfo module.Info

func init() {
	lcrInfo = module.Info{ID: "app.lcr", New: func() module.Module { return &App{info: lcrInfo} }}
	module.Register(lcrInfo)
}

// Causes of app.lcr.
const (
	causeNoRoute    = 3  // no route to destination: no trunk has a rate
	causeCongestion = 34 // no circuit available: all trunks failed
)

// provisionLCR reads the rate tables of app.lcr.
func (a *App) provisionLCR() error {
	p, err := lcr.New(a.cfg.Config)
	if err != nil {
		return fmt.Errorf("app.lcr: %w", err)
	}
	if len(a.cfg.Trunks) == 0 {
		return errors.New("app.lcr: no trunks")
	}
	a.plan = p
	return nil
}

// finalCause tells if a cause is about the called number and not about
// the trunk, so that another trunk gets the same result: the number is
// busy, does not answer, or does not exist.
func finalCause(cause int) bool {
	switch cause {
	case 1, 16, 17, 18, 19, 20, 22, 28, 31:
		return true
	}
	return false
}

// leastCost is app.lcr: it calls a number on the trunk with the lowest
// rate. If the trunk fails (it is busy, down, or at a limit), the call
// goes to the trunk with the next rate. A result about the number
// (busy, no answer, unknown number) ends the call, because another
// trunk would get the same result. Each call has the tariff of its
// trunk, so that the spend limit of the trunk counts its cost.
//
//   - args: args[0] is the number, for example "${EXTEN}"; the dialled
//     number if empty. The options of app.dial follow, for example
//     "ring=45" or "record".
func (a *App) leastCost(ctx context.Context, call module.Call, args []string) error {
	opts, rest := parseOptions(args, 60*time.Second)
	number := module.Dialled(ctx)
	if len(rest) > 0 && rest[0] != "" {
		number = rest[0]
	}
	choices, err := a.plan.Choose(number)
	if err != nil {
		a.log.Info("app.lcr: no route", "number", number, "err", err)
		return call.Hangup(ctx, causeNoRoute)
	}
	if opts.mode == media.ModeData {
		if err := call.SetMode(opts.mode); err != nil {
			return err
		}
	}
	call.Ring(ctx)
	cause := causeCongestion
	for _, c := range choices {
		opts.tariff = &c.Tariff
		var p peer
		p, cause = a.ring(ctx, call, []string{c.Target}, opts)
		if ctx.Err() != nil {
			return ctx.Err() // the caller hung up
		}
		if p != nil {
			a.log.Info("app.lcr: call", "number", number, "trunk", c.Trunk, "rate", c.Tariff.Rate)
			return a.bridge(ctx, call, p, opts)
		}
		if finalCause(cause) {
			break
		}
		a.log.Warn("app.lcr: trunk failed; trying the next", "number", number, "trunk", c.Trunk, "cause", cause)
	}
	return call.Hangup(ctx, cause)
}

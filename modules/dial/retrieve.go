package dial

import (
	"context"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
)

// retrieveInfo is the registry entry of app.retrieve. init sets it.
var retrieveInfo module.Info

func init() {
	retrieveInfo = module.Info{ID: core.RetrieveApp, New: func() module.Module { return &App{info: retrieveInfo} }}
	module.Register(retrieveInfo)
}

// retrieve is app.retrieve: a call that replaces a leg (SIP INVITE with
// Replaces) takes the far side of that leg. The bridge of the leg ends
// the leg. Only a phone of the same user can take the call, for
// example another phone of a shared line. The core runs the app; a
// route does not name it.
//
//   - args: the ID of the leg to replace.
func (a *App) retrieve(ctx context.Context, call module.Call, args []string) error {
	if len(args) != 1 || a.exchange == nil {
		return call.Hangup(ctx, causeUnavailable)
	}
	l, ok := a.exchange.Take(args[0], call.Caller().User)
	if !ok {
		return call.Hangup(ctx, causeNoCall) // the call ended, or it is of another user
	}
	a.log.Info("dial: retrieve", "leg", l.Leg.ID(), "by", call.Caller().User)
	return a.connectLent(ctx, call, l, options{})
}

// connectLent answers a call and connects it to a leg that another
// app lent, for example a parked call or a held call.
//
//   - l: the lent leg; its Release gives it back at the end.
func (a *App) connectLent(ctx context.Context, call module.Call, l module.Lent, opts options) error {
	far := newSide(l.Leg, l.Release)
	call.SetFormat(l.Leg.Media().Format()) // if the caller did not offer it, the bridge converts
	if err := call.Answer(ctx); err != nil {
		far.end(ctx)
		return err
	}
	return a.connect(ctx, newSide(call, nil), far, opts)
}

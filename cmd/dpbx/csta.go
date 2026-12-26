package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/phonectl"
	"github.com/D-Modem/pbx/system/csta"
)

// startCSTA starts the CTI server of the "csta" object; nil starts
// nothing. The server stops when ctx ends.
//
//   - phones: the SIP channel, which gives the line events.
//   - desk: controls the keys of the desk phones; nil refuses
//     AnswerCall, HoldCall and RetrieveCall.
func startCSTA(ctx context.Context, cfg *csta.Config, sw *core.Switch, dp *core.Dialplan, phones module.Module, desk *phonectl.Controller, log *slog.Logger) error {
	if cfg == nil {
		return nil
	}
	lines, ok := phones.(module.LineEvents)
	if !ok {
		return errors.New("csta: the SIP channel gives no line events")
	}
	deps := csta.Deps{
		Watch: lines.WatchLines,
		Originate: func(target, dest string, c guard.Caller, ring time.Duration) (string, <-chan error, error) {
			return sw.Originate(dp, target, dest, c, ring)
		},
		EndCall:  dp.EndCall,
		Redirect: dp.Redirect,
		Log:      log,
	}
	if desk != nil {
		deps.Phone = desk.Do
	}
	srv, err := csta.New(*cfg, deps)
	if err != nil {
		return err
	}
	l, err := srv.Listen()
	if err != nil {
		return err
	}
	go func() {
		if err := srv.Serve(ctx, l); err != nil {
			log.Error("csta: server stopped", "err", err)
		}
	}()
	return nil
}

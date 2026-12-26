package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/auth"
	"github.com/D-Modem/pbx/service/deskpair"
)

// pairDesks logs users in and out of the desks for the desk pairs
// (deskpair.Desks). It uses app.hotdesk when a route uses it, so that
// the log-ins get its end times and its file. Else it uses the switch.
type pairDesks struct {
	dp *core.Dialplan
	sw *core.Switch
}

// app returns app.hotdesk, or nil when no route uses it now.
func (d pairDesks) app() *auth.App {
	a, _ := d.dp.App("app.hotdesk")
	h, _ := a.(*auth.App)
	return h
}

// Login logs a user in at a desk.
func (d pairDesks) Login(desk, user string) error {
	if h := d.app(); h != nil {
		return h.Login(desk, user)
	}
	d.sw.HotLogin(module.HotDesk{Desk: desk, User: user, Since: time.Now()})
	return nil
}

// Logout logs out the user of a desk.
func (d pairDesks) Logout(desk string) bool {
	if h := d.app(); h != nil {
		return h.Logout(desk)
	}
	_, ok := d.sw.HotLogout(desk)
	return ok
}

// DeskUser returns the user at a desk.
func (d pairDesks) DeskUser(desk string) (string, bool) { return d.sw.DeskUser(desk) }

// startDeskPairs starts the desk pairs, if the configuration has them.
// It returns nil for none.
//
//   - ctx: the pairs stop when it ends.
//   - cfg: the configuration; DeskPairs passed Validate.
//   - dp, sw: the dialplan (app.hotdesk) and the switch (the log-ins).
func startDeskPairs(ctx context.Context, cfg *fileConfig, dp *core.Dialplan, sw *core.Switch, log *slog.Logger) (*deskpair.Manager, error) {
	if cfg.DeskPairs == nil {
		return nil, nil
	}
	m, err := deskpair.New(*cfg.DeskPairs, pairDesks{dp: dp, sw: sw}, log)
	if err != nil {
		return nil, err
	}
	go m.Run(ctx)
	return m, nil
}

package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/calendar"
)

// openCalendars opens the calendars of "calendars". It returns nil if
// the configuration has none.
func (cfg *fileConfig) openCalendars(log *slog.Logger) (*calendar.Set, error) {
	if cfg.Calendars == nil {
		return nil, nil
	}
	return calendar.New(*cfg.Calendars, log)
}

// startCalendars opens the calendars, gives them to the modules and
// reads them until ctx ends. Call it before the modules load.
func startCalendars(ctx context.Context, cfg *fileConfig, sw *core.Switch, log *slog.Logger) (*calendar.Set, error) {
	cals, err := cfg.openCalendars(log)
	if cals == nil || err != nil {
		return nil, err
	}
	sw.SetCalendars(cals)
	go cals.Run(ctx)
	return cals, nil
}

// errNoPresence tells that "calendars" → "presence" needs the SIP
// channel.
var errNoPresence = errors.New(`"calendars" → "presence" needs the SIP channel ("sip" in the configuration)`)

// followCalendars sets the presence of the users of
// "calendars" → "presence" from their calendars, through the SIP
// channel.
//
//   - ch: the SIP channel; it must have SetStatus.
func followCalendars(ctx context.Context, cfg *fileConfig, cals *calendar.Set, ch module.Module) error {
	if cals == nil || len(cfg.Calendars.Presence) == 0 {
		return nil
	}
	to, ok := ch.(calendar.StatusSetter)
	if !ok {
		return errNoPresence
	}
	f, err := calendar.NewFollower(cals, cfg.Calendars.Presence, to)
	if err != nil {
		return err
	}
	go f.Run(ctx)
	return nil
}

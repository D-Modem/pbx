package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/calendar"
)

// plainModule is a module with no SetStatus.
type plainModule struct{}

func (plainModule) ModuleInfo() module.Info { return module.Info{ID: "test"} }

// statusModule is a module with SetStatus.
type statusModule struct{ plainModule }

func (statusModule) SetStatus(string, string, string, time.Duration) {}

func TestCalendars(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if c, err := (&fileConfig{}).openCalendars(log); c != nil || err != nil {
		t.Errorf("no calendars: %v %v", c, err)
	}
	cfg := &fileConfig{Calendars: &calendar.Config{
		Sources:  map[string]json.RawMessage{"ann": json.RawMessage(`{"type": "ical", "url": "http://127.0.0.1:1/ann.ics"}`)},
		Presence: []calendar.Presence{{User: "201", Calendar: "ann"}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sw := core.NewSwitch(log)
	cals, err := startCalendars(ctx, cfg, sw, log)
	if err != nil || cals == nil {
		t.Fatalf("%v %v", cals, err)
	}
	if err := followCalendars(ctx, cfg, cals, statusModule{}); err != nil {
		t.Error(err)
	}
	if err := followCalendars(ctx, cfg, cals, plainModule{}); err == nil {
		t.Error("a channel with no SetStatus: no error")
	}
	cfg.Calendars.Presence[0].Calendar = "bob"
	if err := followCalendars(ctx, cfg, cals, statusModule{}); err == nil {
		t.Error("an unknown calendar: no error")
	}
	cfg.Calendars.Sources["bad"] = json.RawMessage(`{"type": "exchange"}`)
	if _, err := cfg.openCalendars(log); err == nil {
		t.Error("an unknown type: no error")
	}
}

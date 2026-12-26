package main

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/lookup"
	"github.com/D-Modem/pbx/system/api"
)

// names is a caller lookup with a fixed map.
type names map[string]string

// CallerName returns the name of a number.
func (n names) CallerName(_ context.Context, number string) (string, bool) {
	v, ok := n[number]
	return v, ok
}

func TestCallerChain(t *testing.T) {
	c := callerChain{names{"1": "site"}, names{"1": "crm", "2": "crm"}}
	for num, want := range map[string]string{"1": "site", "2": "crm", "3": ""} {
		if got, _ := c.CallerName(context.Background(), num); got != want {
			t.Errorf("%s: %q", num, got)
		}
	}
}

func TestEventScript(t *testing.T) {
	cfg := lookup.EventsConfig{Start: "start.star", End: "end.lua"}
	t0 := time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	ans := t0.Add(5 * time.Second)
	f, d := eventScript(api.Event{Type: "call.end", Record: &api.Record{ID: "c1", Src: "+1555", Dst: "201", Disposition: "answered",
		Started: t0, Answered: &ans, Ended: t0.Add(65 * time.Second)}}, cfg)
	if f != "end.lua" || d["seconds"] != 60 || d["from"] != "+1555" || d["answered"] != true {
		t.Errorf("%s %v", f, d)
	}
	f, d = eventScript(api.Event{Type: "call.start", Call: &api.Call{ID: "c1", From: "+1555", Start: t0}}, cfg)
	if f != "start.star" || d["event"] != "start" || d["time"] != "2027-01-05T09:00:00Z" {
		t.Errorf("%s %v", f, d)
	}
	if f, _ := eventScript(api.Event{Type: "alarm.raise"}, cfg); f != "" {
		t.Errorf("alarm: %s", f)
	}
	if f, _ := eventScript(api.Event{Type: "call.start", Call: &api.Call{}}, lookup.EventsConfig{End: "e.lua"}); f != "" {
		t.Errorf("no start script: %s", f)
	}
}

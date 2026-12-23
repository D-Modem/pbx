package core

import (
	"context"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/service/guard"
)

// TestEmergency checks that an emergency call from the site goes to the
// emergency route from any context, a jail included, with the callback
// number and an alert, and that a call from outside goes to the
// Outside route.
func TestEmergency(t *testing.T) {
	d, err := NewDialplanContexts(map[string]Context{
		ContextLocal:    {Routes: map[string]Target{"911": to("local")}},
		ContextIncoming: {Routes: map[string]Target{"_X.": to("incoming")}},
		"courtesy":      {Routes: map[string]Target{"0": to("operator")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.SetEmergency(&Emergency{}, nil); err == nil {
		t.Error("no route is accepted")
	}
	alerts := make(chan EmergencyAlert, 4)
	err = d.SetEmergency(&Emergency{
		Prefixes:        []string{"9"},
		Route:           to("e911 ${EXTEN} ${CALLERID}"),
		Outside:         to("outside"),
		Callback:        map[string]string{"lobby": "+15550001001"},
		DefaultCallback: "+15550001000",
		Location:        map[string]string{"lobby": "Lobby"},
	}, func(a EmergencyAlert) { alerts <- a })
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		caller *guard.Caller
		dest   string
		want   string
	}{
		{"user", nil, "911", "e911 911 +15550001000"},
		{"prefix", nil, "9911", "e911 911 +15550001000"},
		{"test number", nil, "933", "e911 933 +15550001000"},
		{"jailed courtesy line", &guard.Caller{User: "lobby", Context: "courtesy", Origin: guard.OriginPremises}, "911", "e911 911 +15550001001"},
		{"anonymous SIP", &guard.Caller{User: "x", Context: "jail", Origin: guard.OriginOutside}, "911", "outside"},
		{"remote user", &guard.Caller{User: "201", Authenticated: true, Origin: guard.OriginOutside}, "911", "outside"},
		{"trunk", &guard.Caller{User: "+15559998888", Trunk: "telnyx"}, "911", "outside"},
		{"other number", &guard.Caller{User: "lobby", Context: "courtesy", Origin: guard.OriginPremises}, "0", "operator"},
	}
	for _, tc := range tests {
		r := route(t, d, tc.caller, tc.dest)
		if got := strings.Join(r.args, " "); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if strings.HasPrefix(tc.want, "e911") && (!r.caller.Authenticated || r.caller.Context != ContextEmergency) {
			t.Errorf("%s: caller %+v", tc.name, r.caller)
		}
	}
	for range 4 {
		a := <-alerts
		if a.Caller.User == "lobby" && (a.Location != "Lobby" || !strings.Contains(a.Text(), "Lobby")) {
			t.Errorf("alert %+v: %s", a, a.Text())
		}
	}
	select {
	case a := <-alerts:
		t.Errorf("an alert from outside: %+v", a)
	default:
	}

	// A caller from outside that logs in from the jail stays outside; a
	// menu that jumps to 911 on the site is an emergency call.
	jumps := map[string]Context{
		ContextLocal: {Routes: map[string]Target{"911": to("local")}},
		"jail":       {Routes: map[string]Target{"_X.": {App: "app.goto", Args: []string{"local", "911"}}}},
	}
	if err := d.SetContexts(jumps); err != nil {
		t.Fatal(err)
	}
	if r := route(t, d, &guard.Caller{User: "x", Context: "jail"}, "55"); r.args[0] != "outside" {
		t.Errorf("a jump from the jail: %v", r.args)
	}
	if r := route(t, d, &guard.Caller{User: "lobby", Context: "jail", Origin: guard.OriginPremises}, "55"); !strings.HasPrefix(r.args[0], "e911 911") {
		t.Errorf("a jump from a courtesy line: %v", r.args)
	}
	<-alerts

	if err := d.SetEmergency(nil, nil); err != nil || d.EmergencyNumbers() != nil {
		t.Fatal("still on")
	}
	if r := route(t, d, nil, "911"); r.args[0] != "local" {
		t.Errorf("off: %v", r.args)
	}
}

// BenchmarkRouteEmergencyMiss measures the cost of the emergency check
// for a call to a number that is not an emergency number.
func BenchmarkRouteEmergencyMiss(b *testing.B) {
	d, err := NewDialplanContexts(map[string]Context{ContextLocal: {Routes: map[string]Target{"600": to("x")}}}, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	if err := d.SetEmergency(&Emergency{Prefixes: []string{"9"}, Route: to("e"), Outside: to("o")}, nil); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if done, _ := d.routeEmergency(context.Background(), nil, "600", nil); done {
			b.Fatal("600 is an emergency number")
		}
	}
}

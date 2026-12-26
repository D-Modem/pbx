package dial

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestExecutiveFilter checks which callers ring the executive and
// which ring the assistant, and the feature that turns the filter off.
func TestExecutiveFilter(t *testing.T) {
	a, _, ch, f := setup(t, "app.dial", nil)
	a.cfg.Executives = map[string]ExecConfig{"201": {Assistant: "sip:202", Allow: []string{"203", "+15555550100"}}}
	cases := []struct {
		name string
		from guard.Caller
		args []string
		want string
	}{
		{"outside caller", guard.Caller{User: "5555550199", Trunk: "pstn"}, nil, "sip:202"},
		{"allowed number", guard.Caller{User: "5555550100", Trunk: "pstn"}, nil, "sip:201"},
		{"short number from a trunk", guard.Caller{User: "203", Trunk: "pstn"}, nil, "sip:202"},
		{"allowed user", guard.Caller{User: "203", Authenticated: true}, nil, "sip:201"},
		{"other user", guard.Caller{User: "204", Authenticated: true}, nil, "sip:202"},
		{"assistant", guard.Caller{User: "202", Authenticated: true}, nil, "sip:201"},
		{"transfer", guard.Caller{User: "5555550199", Trunk: "pstn"}, []string{"nofilter"}, "sip:201"},
	}
	for _, c := range cases {
		call := newCall()
		call.From = &c.from
		n := len(ch.dialled)
		wait(t, run(a, call, append([]string{"sip:201"}, c.args...)...))
		if got := ch.dialled[n:]; len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: dialled %v, want %s", c.name, got, c.want)
		}
	}

	// The forwards of the assistant apply; voicemail is the box of
	// the executive.
	f.SetUserFeatures(context.Background(), "202", module.UserFeatures{DND: true})
	call := newCall()
	call.From = &guard.Caller{User: "5555550199", Trunk: "pstn"}
	g, ok := errors.AsType[*module.Goto](wait(t, run(a, call, "sip:201", "vm")))
	if !ok || g.Exten != "201" {
		t.Errorf("voicemail: %+v", g)
	}
	f.SetUserFeatures(context.Background(), "202", module.UserFeatures{DND: true, ForwardBusy: "300"})
	if g, ok := errors.AsType[*module.Goto](wait(t, run(a, call, "sip:201", "vm"))); !ok || g.Exten != "300" {
		t.Errorf("forward of the assistant: %+v", g)
	}

	f.SetUserFeatures(context.Background(), "201", module.UserFeatures{FilterOff: true})
	call = newCall()
	call.From = &guard.Caller{User: "5555550199", Trunk: "pstn"}
	n := len(ch.dialled)
	wait(t, run(a, call, "sip:201"))
	if got := ch.dialled[n:]; len(got) != 1 || got[0] != "sip:201" {
		t.Errorf("filter off: dialled %v", got)
	}
}

// TestCheckExecutives checks that a bad executive is refused.
func TestCheckExecutives(t *testing.T) {
	a, _, _, _ := setup(t, "app.dial", nil)
	for _, m := range []map[string]ExecConfig{
		{"201": {}},
		{"201": {Assistant: "sip:201"}},
		{"201": {Assistant: "sip:202"}, "202": {Assistant: "sip:203"}},
	} {
		if checkExecutives(m, a.localUser) == nil {
			t.Errorf("%v: no error", m)
		}
	}
	if err := checkExecutives(map[string]ExecConfig{"201": {Assistant: "sip:202"}}, a.localUser); err != nil {
		t.Error(err)
	}
}

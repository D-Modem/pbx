package core

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
)

// fixedScreen gives one verdict to each caller.
type fixedScreen struct {
	v    Verdict
	seen *guard.Caller
}

func (f *fixedScreen) Screen(_ context.Context, c guard.Caller) Verdict {
	*f.seen = c
	return f.v
}

// TestScreen checks a blocked call, a call that goes to the screening
// context with a new name, and a call from a user, which is not
// screened.
func TestScreen(t *testing.T) {
	d, err := NewDialplanContexts(map[string]Context{
		ContextLocal:    {Routes: map[string]Target{"600": to("local")}},
		ContextIncoming: {Routes: map[string]Target{"600": to("incoming")}},
		"screening":     {Routes: map[string]Target{"600": to("screened")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var seen guard.Caller
	fs := &fixedScreen{seen: &seen}
	d.SetScreener(fs)
	trunk := &guard.Caller{User: "+15551234567", Trunk: "telnyx", Attest: "C"}

	fs.v = Verdict{Block: true}
	c := &moduletest.Call{From: trunk}
	if err := d.Route(context.Background(), c, "600"); !errors.Is(err, ErrBlocked) || c.Cause != CauseRejected {
		t.Fatalf("blocked: %v, cause %d", err, c.Cause)
	}
	if seen.Attest != "C" {
		t.Errorf("the screen saw %+v", seen)
	}

	fs.v = Verdict{Context: "screening", Name: "ACME"}
	r := route(t, d, trunk, "600")
	if r.args[0] != "screened" || r.caller.Name != "ACME" || r.caller.User != "+15551234567" {
		t.Fatalf("screened: %v %+v", r.args, r.caller)
	}

	seen = guard.Caller{}
	if r := route(t, d, nil, "600"); r.args[0] != "local" || seen.User != "" {
		t.Fatalf("a user call was screened: %v", r.args)
	}
	d.SetScreener(nil)
	if r := route(t, d, trunk, "600"); r.args[0] != "incoming" {
		t.Fatalf("no screen: %v", r.args)
	}
}

// namesBook is a phonebook that knows one number.
type namesBook struct{ module.Phonebook }

func (namesBook) Name(n string) (string, bool) { return "Supplier", n == "+15551234567" }

// TestPhonebookNames checks that the phonebook gives the caller name of
// a trunk call, over the name of the screen, and not of a user call.
func TestPhonebookNames(t *testing.T) {
	d, err := NewDialplanContexts(map[string]Context{
		ContextLocal:    {Routes: map[string]Target{"600": to("local")}},
		ContextIncoming: {Routes: map[string]Target{"600": to("incoming")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetScreener(&fixedScreen{seen: new(guard.Caller), v: Verdict{Name: "CNAM NAME"}})
	d.SetPhonebook(namesBook{})
	if r := route(t, d, &guard.Caller{User: "+15551234567", Trunk: "t"}, "600"); r.caller.Name != "Supplier" {
		t.Errorf("known number: %q", r.caller.Name)
	}
	if r := route(t, d, &guard.Caller{User: "+15550000000", Trunk: "t"}, "600"); r.caller.Name != "CNAM NAME" {
		t.Errorf("unknown number: %q", r.caller.Name)
	}
	if r := route(t, d, &guard.Caller{User: "+15551234567", Authenticated: true}, "600"); r.caller.Name != "" {
		t.Errorf("user call: %q", r.caller.Name)
	}
}

// crmNames is a caller lookup that knows two numbers.
type crmNames struct{}

func (crmNames) CallerName(_ context.Context, n string) (string, bool) {
	switch n {
	case "+15551234567":
		return "CRM Supplier", true
	case "+15552222222":
		return "Ada Lovelace (Acme)", true
	}
	return "", false
}

// TestCallerLookup checks that the CRM name is over the name of the
// screen and under the name of the phonebook.
func TestCallerLookup(t *testing.T) {
	d, err := NewDialplanContexts(map[string]Context{
		ContextIncoming: {Routes: map[string]Target{"600": to("incoming")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetScreener(&fixedScreen{seen: new(guard.Caller), v: Verdict{Name: "CNAM NAME"}})
	d.SetPhonebook(namesBook{})
	d.SetCallerLookup(crmNames{})
	for number, want := range map[string]string{"+15551234567": "Supplier", "+15552222222": "Ada Lovelace (Acme)", "+15550000000": "CNAM NAME"} {
		if r := route(t, d, &guard.Caller{User: number, Trunk: "t"}, "600"); r.caller.Name != want {
			t.Errorf("%s: %q, want %q", number, r.caller.Name, want)
		}
	}
}

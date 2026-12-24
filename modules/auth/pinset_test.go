package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// newPinset makes app.pinset with two sets and short waits.
func newPinset(t *testing.T) *App {
	t.Helper()
	a := &App{info: pinsetInfo}
	if err := a.Provision(testHost{}); err != nil {
		t.Fatal(err)
	}
	a.cfg.Sets = map[string]Pinset{
		"intl":    {Pins: map[string]string{"4821": "sales", "9999": ""}},
		"clients": {Codes: true},
	}
	a.cfg.Tries, a.wait, a.failTime = 1, 300*time.Millisecond, 20*time.Millisecond
	return a
}

// TestPinset checks a correct PIN, the account code in the notes, the
// default account code, the client codes and a wrong PIN.
func TestPinset(t *testing.T) {
	a := newPinset(t)
	for _, tc := range []struct {
		set, keys, account string
	}{
		{"intl", "4821#", "sales"},
		{"intl", "9999#", "intl"},
		{"clients", "70412#", "70412"},
	} {
		notes := &module.Notes{}
		err, c := runArgs(module.WithNotes(context.Background(), notes), a, tc.keys, tc.set, "outbound")
		g, ok := errors.AsType[*module.Goto](err)
		if !ok || g.Context != "outbound" || g.Exten != "" || g.Caller != nil {
			t.Fatalf("%s %q: %v", tc.set, tc.keys, err)
		}
		if got := notes.Account(); got != tc.account || !c.Answered {
			t.Errorf("%s %q: account %q, want %q", tc.set, tc.keys, got, tc.account)
		}
	}
	for _, keys := range []string{"1111#", ""} {
		err, c := runArgs(context.Background(), a, keys, "intl", "outbound")
		if err != nil || c.Cause != causeRejected {
			t.Errorf("keys %q: err %v, cause %d", keys, err, c.Cause)
		}
	}
	// The second failed call starts the ban: the next call is refused
	// with no answer.
	err, c := runArgs(context.Background(), a, "4821#", "intl", "outbound")
	if err != nil || c.Cause != causeRejected || c.Answered {
		t.Errorf("banned caller: err %v, cause %d, answered %v", err, c.Cause, c.Answered)
	}
}

// TestPinsetConfig checks the errors of the configuration and of the
// arguments.
func TestPinsetConfig(t *testing.T) {
	for _, bad := range []map[string]Pinset{
		{"x": {}},
		{"x": {Codes: true, Pins: map[string]string{"1": ""}}},
		{"x": {Pins: map[string]string{"12a": ""}}},
	} {
		if checkPinsets(bad) == nil {
			t.Errorf("%v passed", bad)
		}
	}
	a := newPinset(t)
	if err, _ := runArgs(context.Background(), a, "", "intl"); err == nil {
		t.Error("no error without a context")
	}
	if err, _ := runArgs(context.Background(), a, "", "nobody", "outbound"); err == nil {
		t.Error("no error for an unknown set")
	}
}

package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	_ "github.com/D-Modem/pbx/modules/jump"
	"github.com/D-Modem/pbx/service/guard"
)

// ran is the error of app.core.ran: it tells which route ran, and for
// which caller.
type ran struct {
	args    []string
	caller  guard.Caller
	dialled string // module.Dialled of the context of Run
}

func (r *ran) Error() string { return "ran " + strings.Join(r.args, " ") }

// ranApp returns a *ran, so that a test sees the route that ran.
type ranApp struct{}

var ranInfo = module.Info{ID: "app.core.ran", New: func() module.Module { return ranApp{} }}

func init() { module.Register(ranInfo) }

func (ranApp) ModuleInfo() module.Info { return ranInfo }
func (ranApp) Run(ctx context.Context, c module.Call, args []string) error {
	return &ran{args: args, caller: c.Caller(), dialled: module.Dialled(ctx)}
}

// route routes a call and returns the route that ran.
//
//   - from: the caller; nil is an authenticated user.
func route(t *testing.T, d *Dialplan, from *guard.Caller, dest string) *ran {
	t.Helper()
	err := d.Route(context.Background(), &moduletest.Call{From: from}, dest)
	r, ok := errors.AsType[*ran](err)
	if !ok {
		t.Fatalf("%s: %v", dest, err)
	}
	return r
}

// to is a route to app.core.ran with one argument.
func to(arg string) Target { return Target{App: "app.core.ran", Args: []string{arg}} }

// TestContexts checks the context of a caller, the includes and their
// order, and a jump that logs a caller in.
func TestContexts(t *testing.T) {
	user := guard.Caller{Authenticated: true, User: "201"}
	d, err := NewDialplanContexts(map[string]Context{
		ContextLocal: {Routes: map[string]Target{"600": to("local"), "_2XX": to("user ${EXTEN}")}, Include: []string{"common"}},
		"common":     {Routes: map[string]Target{"600": to("common"), "611": to("common")}, Include: []string{ContextLocal}}, // a loop of includes is harmless
		"jail": {Routes: map[string]Target{
			"_X.": {App: "app.goto", Args: []string{"login", "${EXTEN}"}},
		}},
		"login": {Routes: map[string]Target{"_X.": to("login ${EXTEN}")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	if r := route(t, d, nil, "600"); r.args[0] != "local" {
		t.Errorf("600 went to %v; the own routes come before includes", r.args)
	}
	if r := route(t, d, nil, "611"); r.args[0] != "common" {
		t.Errorf("611 went to %v", r.args)
	}
	if r := route(t, d, &guard.Caller{Trunk: "pstn"}, "611"); r.args[0] != "common" {
		t.Errorf("incoming 611 went to %v; incoming includes local by default", r.args)
	}
	jailed := &guard.Caller{User: "anon", Context: "jail"}
	if r := route(t, d, jailed, "205"); r.args[0] != "login 205" {
		t.Errorf("jail 205 went to %v", r.args)
	}

	// A jump with a caller: the next route sees the new caller.
	d2, err := NewDialplanContexts(map[string]Context{
		ContextLocal: {Routes: map[string]Target{"_2XX": to("user")}},
		"jail":       {Routes: map[string]Target{"_X.": {App: "app.core.login"}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	loginAs = user
	// The caller keeps its origin: a log-in from the jail stays outside.
	outsideUser := user
	outsideUser.Origin = guard.OriginOutside
	if r := route(t, d2, jailed, "205"); r.args[0] != "user" || r.caller != outsideUser {
		t.Errorf("after the log-in: %v as %+v", r.args, r.caller)
	}
	if err := d2.Route(context.Background(), &moduletest.Call{From: jailed}, "999x"); !errors.Is(err, ErrNoRoute) {
		t.Errorf("err %v, want ErrNoRoute", err)
	}
}

// loginAs is the caller that app.core.login gives.
var loginAs guard.Caller

// loginApp jumps to ContextLocal as loginAs.
type loginApp struct{}

var loginInfo = module.Info{ID: "app.core.login", New: func() module.Module { return loginApp{} }}

func init() { module.Register(loginInfo) }

func (loginApp) ModuleInfo() module.Info { return loginInfo }
func (loginApp) Run(context.Context, module.Call, []string) error {
	c := loginAs
	return &module.Goto{Context: ContextLocal, Caller: &c}
}

// TestContextErrors checks a missing include, an unknown context and a
// loop of jumps.
func TestContextErrors(t *testing.T) {
	if _, err := NewDialplanContexts(map[string]Context{"a": {Include: []string{"b"}}}, nil); err == nil {
		t.Error("no error for an include of a missing context")
	}
	d, err := NewDialplanContexts(map[string]Context{
		"a": {Routes: map[string]Target{"1": {App: "app.goto", Args: []string{"b"}}}},
		"b": {Routes: map[string]Target{"1": {App: "app.goto", Args: []string{"a"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	c := &moduletest.Call{From: &guard.Caller{Context: "nowhere"}}
	if err := d.Route(context.Background(), c, "1"); !errors.Is(err, ErrNoRoute) || c.Cause != CauseUnallocated {
		t.Errorf("unknown context: err %v, cause %d", err, c.Cause)
	}
	c = &moduletest.Call{From: &guard.Caller{Context: "a"}}
	if err := d.Route(context.Background(), c, "1"); err == nil || !strings.Contains(err.Error(), "jumps") || c.Cause != CauseNormal {
		t.Errorf("loop: err %v, cause %d", err, c.Cause)
	}
}

// fallbackApp jumps to a number with no route and the fallback "i".
type fallbackApp struct{}

var fallbackInfo = module.Info{ID: "app.core.fallback", New: func() module.Module { return fallbackApp{} }}

func init() { module.Register(fallbackInfo) }

func (fallbackApp) ModuleInfo() module.Info { return fallbackInfo }
func (fallbackApp) Run(context.Context, module.Call, []string) error {
	return &module.Goto{Context: "menu", Exten: "7", Fallback: "i"}
}

// TestFallbackAndVariables checks Goto.Fallback and the variables of
// the arguments.
func TestFallbackAndVariables(t *testing.T) {
	d, err := NewDialplanContexts(map[string]Context{
		ContextLocal: {Routes: map[string]Target{
			"1":      {App: "app.core.fallback"},
			"2":      to("${CALLERID}/${CONTEXT}/${EXTEN}"),
			"_*72X.": to("${EXTEN:3}|${EXTEN:9}|${EXTEN:0}"),
		}},
		"menu": {Routes: map[string]Target{"i": to("invalid"), "1": to("one")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if r := route(t, d, nil, "1"); r.args[0] != "invalid" {
		t.Errorf("fallback: %v", r.args)
	}
	if r := route(t, d, &guard.Caller{Authenticated: true, User: "+1 (555) <x>"}, "2"); r.args[0] != "+1555x/local/2" || r.dialled != "2" {
		t.Errorf("variables: %v", r.args)
	}
	if r := route(t, d, nil, "*72202"); r.args[0] != "202||*72202" {
		t.Errorf("offset: %v", r.args)
	}
}

// TestInvalidRoute checks that a number with no route goes to the
// route "i" of the context, with ${EXTEN} as the dialled number.
func TestInvalidRoute(t *testing.T) {
	d, err := NewDialplanContexts(map[string]Context{
		ContextLocal: {Routes: map[string]Target{"i": to("${EXTEN}"), "201": to("phone")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if r := route(t, d, nil, "5550100"); r.args[0] != "5550100" {
		t.Errorf("no route: %v", r.args)
	}
	if r := route(t, d, nil, "201"); r.args[0] != "phone" {
		t.Errorf("route: %v", r.args)
	}
}

// TestUserContexts checks the line class of a user: its calls use its
// context, the restrictor comes first, and an unknown context is
// refused.
func TestUserContexts(t *testing.T) {
	d, err := NewDialplanContexts(map[string]Context{
		ContextLocal: {Routes: map[string]Target{"1": to("local")}},
		"payphone":   {Routes: map[string]Target{"1": to("pay")}},
		"lobby":      {Routes: map[string]Target{"1": to("lobby")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.SetUserContexts(map[string]string{"201": "payphone", "test": "payphone"}); err != nil {
		t.Fatal(err)
	}
	for user, want := range map[string]string{"201": "pay", "202": "local"} {
		if r := route(t, d, &guard.Caller{Authenticated: true, User: user}, "1"); r.args[0] != want {
			t.Errorf("%s: %v, want %s", user, r.args, want)
		}
	}
	d.SetRestrictor(roomRule{})
	if r := route(t, d, &guard.Caller{Authenticated: true, User: "test"}, "1"); r.args[0] != "lobby" {
		t.Errorf("restrictor first: %v", r.args)
	}
	if d.SetUserContexts(map[string]string{"201": "nowhere"}) == nil {
		t.Error("unknown context passed")
	}
}

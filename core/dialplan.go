// Package core joins the modules of D-PBX: it routes the calls that the
// channel drivers receive to dialplan applications.
//
// The dialplan comes from the configuration file or from the store
// (cmd/dpbx).
package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// Target is the destination of one route: a dialplan application and
// its arguments.
type Target struct {
	App  string   // the module ID, for example "app.echo"
	Args []string // the arguments to the app, for example ["data"]
}

// Q.850 cause codes that the core uses.
const (
	CauseUnallocated = 1  // no route for the number
	CauseNormal      = 16 // normal clearing
	CauseUnavailable = 47 // resource unavailable: for example an app that does not load
)

// ErrNoRoute tells that the dialplan has no route for a number.
var ErrNoRoute = errors.New("core: no route")

// The contexts that every dialplan has. A context is a named set of
// routes, as in Asterisk.
const (
	ContextLocal    = "local"    // the default for calls from authenticated users
	ContextIncoming = "incoming" // the default for calls from trunks, trusted addresses and anonymous callers
)

// maxJumps is the number of times that one call can go to another
// context (module.Goto). It stops a loop of two contexts.
const maxJumps = 16

// Context is one named set of routes.
type Context struct {
	// Routes maps a dialled number or pattern to its target.
	Routes map[string]Target `json:"routes"`
	// Include names other contexts. A number that has no route here is
	// looked up in them, in this order, as "include" in Asterisk.
	Include []string `json:"include"`
}

// Dialplan maps dialled numbers to apps. It implements module.Router.
// It has named contexts. The channel driver puts the context of a call
// in guard.Caller.Context; if it is empty, a call from an
// authenticated user uses ContextLocal, and other calls use
// ContextIncoming. It is safe for concurrent use. SetContexts changes
// the routes while calls run.
type Dialplan struct {
	contexts atomic.Pointer[map[string][]*table] // a context to its table and the tables of its includes, in search order

	mu   sync.Mutex            // for apps when SetContexts loads an app
	apps map[string]module.App // one loaded instance for each app ID; it only grows
	host func(id string) module.Host

	calls      callTable                           // the calls that run now
	recorder   atomic.Pointer[module.CallRecorder] // gets a record of each call; nil: no records
	observer   atomic.Pointer[Observer]            // gets the start of each route; nil: none
	screener   atomic.Pointer[Screener]            // checks the calls from trunks; nil: none
	phonebook  atomic.Pointer[module.Phonebook]    // the caller names of trunk calls; nil: none
	names      atomic.Pointer[CallerLookup]        // the caller names from a CRM; nil: none
	emergency  atomic.Pointer[emergency]           // the handling of emergency numbers; nil: none
	hotDesks   atomic.Pointer[module.HotDesks]     // the users at shared phones; nil: none
	restrictor atomic.Pointer[Restrictor]          // the contexts of some local users; nil: none
	userCtx    atomic.Pointer[map[string]string]   // the line class (context) of some local users; nil: none
	lastCalls  lastCalls                           // the last calls of each local user
	usersOnce  sync.Once                           // makes users at the first use
	users      module.LocalUsers                   // the host that finds the local users; nil: none
}

// table is one set of routes.
type table struct {
	routes    map[string]Target // the literal keys
	byPattern map[string]Target // the pattern keys, without "_"
	patterns  []string          // the keys of byPattern, in match order
}

// newTable sorts routes into literal keys and patterns.
//
//   - routes: the number or pattern to its target.
func newTable(routes map[string]Target) *table {
	tb := &table{routes: make(map[string]Target), byPattern: make(map[string]Target)}
	for k, t := range routes {
		if isPattern(k) {
			tb.byPattern[k[1:]] = t
			tb.patterns = append(tb.patterns, k[1:])
		} else {
			tb.routes[k] = t
		}
	}
	sortPatterns(tb.patterns)
	return tb
}

// lookup finds the target for a number: a literal key first, then the
// first pattern that matches.
func (tb *table) lookup(dest string) (Target, bool) {
	if t, ok := tb.routes[dest]; ok {
		return t, true
	}
	for _, p := range tb.patterns {
		if match(p, dest) {
			return tb.byPattern[p], true
		}
	}
	return Target{}, false
}

// NewDialplan loads one instance of each app that the routes use. All
// calls use the same routes.
//
//   - routes: the dialled number (or SIP user) or pattern to its
//     target. A key that starts with "_" is a pattern (pattern.go).
//     "${EXTEN}" in the arguments becomes the dialled number,
//     "${CALLERID}" the caller ID (callerID), "${DIVERTED}" the user
//     that forwarded the call (callerID of Caller.Diverted) and
//     "${CONTEXT}" the context.
//   - host: makes the host of an app instance; nil gives no host.
func NewDialplan(routes map[string]Target, host func(id string) module.Host) (*Dialplan, error) {
	return NewDialplanIn(routes, nil, host)
}

// NewDialplanIn is NewDialplan with separate routes for incoming calls.
//
//   - local: the routes of ContextLocal.
//   - incoming: the routes of ContextIncoming. nil makes
//     ContextIncoming include ContextLocal.
//   - host: makes the host of an app instance; nil gives no host.
func NewDialplanIn(local, incoming map[string]Target, host func(id string) module.Host) (*Dialplan, error) {
	return NewDialplanContexts(routeContexts(local, incoming), host)
}

// NewDialplanContexts makes a dialplan with named contexts.
//
//   - contexts: the context name to its routes and includes.
//     ContextLocal and ContextIncoming are added if they are missing:
//     ContextIncoming then includes ContextLocal.
//   - host: makes the host of an app instance; nil gives no host.
func NewDialplanContexts(contexts map[string]Context, host func(id string) module.Host) (*Dialplan, error) {
	d := &Dialplan{apps: make(map[string]module.App), host: host}
	if err := d.SetContexts(contexts); err != nil {
		return nil, errors.Join(err, d.Close())
	}
	return d, nil
}

// routeContexts makes the two default contexts from route maps.
//
//   - local: the routes of ContextLocal.
//   - incoming: the routes of ContextIncoming; nil makes it include
//     ContextLocal.
func routeContexts(local, incoming map[string]Target) map[string]Context {
	cs := map[string]Context{ContextLocal: {Routes: local}}
	if incoming != nil {
		cs[ContextIncoming] = Context{Routes: incoming}
	}
	return cs
}

// SetRoutes replaces the routes with the two default contexts. See
// SetContexts.
//
//   - local: the routes of ContextLocal.
//   - incoming: the routes of ContextIncoming. nil makes
//     ContextIncoming include ContextLocal.
func (d *Dialplan) SetRoutes(local, incoming map[string]Target) error {
	return d.SetContexts(routeContexts(local, incoming))
}

// SetContexts replaces all contexts. The calls that run keep their
// app. SetContexts loads the apps that the new routes need and the
// dialplan does not have. The loaded apps stay loaded, so that an app
// with a socket or a worker pool does not start again. If an app does
// not load, or an include names a context that is not there, the
// routes do not change.
//
//   - contexts: the context name to its routes and includes.
//     ContextLocal and ContextIncoming are added if they are missing:
//     ContextIncoming then includes ContextLocal.
func (d *Dialplan) SetContexts(contexts map[string]Context) error {
	cs := make(map[string]Context, len(contexts)+2)
	maps.Copy(cs, contexts)
	if _, ok := cs[ContextLocal]; !ok {
		cs[ContextLocal] = Context{}
	}
	if _, ok := cs[ContextIncoming]; !ok {
		cs[ContextIncoming] = Context{Include: []string{ContextLocal}}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	tables := make(map[string]*table, len(cs))
	for name, c := range cs {
		for _, inc := range c.Include {
			if _, ok := cs[inc]; !ok {
				return fmt.Errorf("core: context %q includes %q, which is not there", name, inc)
			}
		}
		for _, t := range c.Routes {
			if err := d.loadApp(t.App); err != nil {
				return err
			}
		}
		tables[name] = newTable(c.Routes)
	}
	// Flatten the includes now, so that a call does no graph walk and
	// a loop of includes is harmless.
	search := make(map[string][]*table, len(cs))
	for name := range cs {
		var order []*table
		seen := make(map[string]bool)
		var walk func(n string)
		walk = func(n string) {
			if seen[n] {
				return
			}
			seen[n] = true
			order = append(order, tables[n])
			for _, inc := range cs[n].Include {
				walk(inc)
			}
		}
		walk(name)
		search[name] = order
	}
	d.contexts.Store(&search)
	return nil
}

// loadApp loads one instance of an app, if the dialplan does not have
// one. The caller holds d.mu.
//
//   - id: the module ID of the app.
func (d *Dialplan) loadApp(id string) error {
	if _, ok := d.apps[id]; ok {
		return nil
	}
	var h module.Host
	if d.host != nil {
		h = d.host(id)
	}
	m, err := module.Load(id, h)
	if err != nil {
		return err
	}
	app, ok := m.(module.App)
	if !ok {
		return errors.Join(fmt.Errorf("core: %s is not an app", id), module.Close(m))
	}
	d.apps[id] = app
	return nil
}

// App returns the loaded instance of an app, for example to show the
// rooms of app.conference in the control API.
//
//   - id: the module ID of the app.
func (d *Dialplan) App(id string) (module.App, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a, ok := d.apps[id]
	return a, ok
}

// InvalidExten is the route of a context for the numbers that have no
// route, as "i" in Asterisk.
const InvalidExten = "i"

// Route runs the app of the route for dest. If there is no route, it
// runs the route InvalidExten of the context, or else rejects the call
// with cause 1 (unallocated number). If the app
// returns a *module.Goto, Route runs the route of the new context and
// number, at most maxJumps times.
//
//   - call: the incoming call. guard.Caller.Context selects the
//     context (see Dialplan).
//   - dest: the dialled number.
func (d *Dialplan) Route(ctx context.Context, call module.Call, dest string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Each call keeps a record: for the CDR, and for the last call of
	// each user (LastCall).
	{
		rc := newRecordedCall(call, dest)
		ctx, call = module.WithNotes(ctx, rc.notes), rc
		defer func() {
			rec := rc.record(ctx)
			d.lastCalls.remember(rec, rc.lastExten(), rc.notes.Rang(), d.localUser)
			if r := d.recorder.Load(); r != nil {
				(*r).RecordCall(rec)
			}
		}()
	}
	if c, ok := d.atDesk(call.Caller()); ok {
		// A call from a shared phone is a call from the user that is
		// logged in at it.
		call = &asCaller{Call: call, caller: c}
	}
	if c, ok := d.restrict(call.Caller()); ok {
		call = &asCaller{Call: call, caller: c}
	}
	name := contextOf(call.Caller())
	call, name, err := d.screen(ctx, call, name)
	if err != nil {
		return err
	}
	if r, ok := module.As[module.Replacing](call); ok && r.Replaces() != "" {
		return d.retrieve(ctx, call, name, dest, r.Replaces(), cancel)
	}
	fallback := "" // the number to try if dest has no route (module.Goto)
	for jump := 0; ; jump++ {
		// Emergency numbers come before the contexts, so that no jail
		// can stop them. The screen before only checks trunk calls,
		// which are always outside.
		if done, err := d.routeEmergency(ctx, call, dest, cancel); done {
			return err
		}
		t, ok := d.lookup(name, dest)
		if !ok && fallback != "" {
			dest, fallback = fallback, ""
			t, ok = d.lookup(name, dest)
		}
		if !ok {
			// A number with no route goes to the route "i" (invalid) of
			// the context, if there is one, for example an intercept
			// message. ${EXTEN} stays the dialled number.
			t, ok = d.lookup(name, InvalidExten)
		}
		if !ok {
			return errors.Join(fmt.Errorf("%w for %q in context %q", ErrNoRoute, dest, name), call.Hangup(ctx, CauseUnallocated))
		}
		err := d.run(ctx, call, name, dest, t, cancel)
		g, isGoto := errors.AsType[*module.Goto](err)
		if !isGoto {
			return err
		}
		if jump == maxJumps {
			return errors.Join(fmt.Errorf("core: more than %d jumps; the last went to %q", maxJumps, g.Context), call.Hangup(ctx, CauseNormal))
		}
		if g.Caller != nil {
			// A log-in does not move the caller: a caller from outside
			// that logs in from the jail stays outside.
			nc := *g.Caller
			if nc.Origin == "" {
				nc.Origin = originOf(call.Caller())
			}
			call = &asCaller{Call: call, caller: nc}
		}
		if g.Context != "" {
			name = g.Context
		}
		if g.Exten != "" {
			dest = g.Exten
		}
		fallback = g.Fallback
	}
}

// run runs the app of one route and records the call in the call
// table while it runs.
//
//   - call: the call.
//   - cname, dest: the context and the number of the route, for the
//     call table.
//   - t: the target of the route.
//   - cancel: stops the call; the call table keeps it for EndCall.
func (d *Dialplan) run(ctx context.Context, call module.Call, cname, dest string, t Target, cancel context.CancelFunc) error {
	caller := call.Caller()
	vars := strings.NewReplacer("${EXTEN}", dest, "${CALLERID}", callerID(caller.User), "${DIVERTED}", callerID(caller.Diverted), "${CONTEXT}", cname)
	args := make([]string, len(t.Args))
	for i, a := range t.Args {
		args[i] = vars.Replace(extenOffset.ReplaceAllStringFunc(a, func(m string) string { return skip(dest, m) }))
	}
	d.mu.Lock()
	app := d.apps[t.App]
	d.mu.Unlock()

	if rc, ok := module.As[*recordedCall](call); ok {
		rc.route(cname, t.App, dest)
	}
	info := CallInfo{
		ID: call.ID(), From: caller.User, Trunk: caller.Trunk, Authenticated: caller.Authenticated,
		Context: cname, Dest: dest, App: t.App, Start: time.Now(),
	}
	// The app runs in its own context, so that Redirect can stop it
	// and the call goes on.
	actx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	remove := d.calls.add(info, cancel, stop)
	defer remove()
	if o := d.observer.Load(); o != nil {
		(*o).CallStarted(info)
	}
	err := app.Run(module.WithDialled(actx, dest), call, args)
	if g, ok := context.Cause(actx).(*module.Goto); ok && ctx.Err() == nil {
		return g // a redirect: the route loop runs the new number
	}
	return err
}

// RetrieveApp is the app that connects a call that replaces a leg
// (module.Replacing) to the far side of that leg.
const RetrieveApp = "app.retrieve"

// retrieve runs RetrieveApp for a call that replaces a leg, in place
// of the route of its number. The app loads at the first use.
//
//   - id: the ID of the leg to replace.
func (d *Dialplan) retrieve(ctx context.Context, call module.Call, cname, dest, id string, cancel context.CancelFunc) error {
	d.mu.Lock()
	err := d.loadApp(RetrieveApp)
	d.mu.Unlock()
	if err != nil {
		return errors.Join(err, call.Hangup(ctx, CauseUnavailable))
	}
	return d.run(ctx, call, cname, dest, Target{App: RetrieveApp, Args: []string{id}}, cancel)
}

// extenOffset finds "${EXTEN:n}": the dialled number without its first
// n characters, as in Asterisk. A feature code such as "*72" + a
// number uses it to get the number.
var extenOffset = regexp.MustCompile(`\$\{EXTEN:([0-9]+)\}`)

// skip returns dest without the first n characters, where m is a match
// of extenOffset. A number longer than dest gives "".
func skip(dest, m string) string {
	n, _ := strconv.Atoi(extenOffset.FindStringSubmatch(m)[1])
	if n >= len(dest) {
		return ""
	}
	return dest[n:]
}

// callerID returns the caller ID for "${CALLERID}": only digits,
// letters and + * #. A trunk or an anonymous caller sets the caller ID
// as it wants, so the other characters are removed.
func callerID(user string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '+', r == '*', r == '#':
			return r
		}
		return -1
	}, user)
}

// contextOf returns the context of a caller: the context that the
// channel set, or the default for the caller.
func contextOf(c guard.Caller) string {
	switch {
	case c.Context != "":
		return c.Context
	case c.Authenticated:
		return ContextLocal
	default:
		return ContextIncoming
	}
}

// lookup finds the target for a number in a context and its includes.
//
//   - name: the context.
//   - dest: the dialled number.
func (d *Dialplan) lookup(name, dest string) (Target, bool) {
	for _, tb := range (*d.contexts.Load())[name] {
		if t, ok := tb.lookup(dest); ok {
			return t, true
		}
	}
	return Target{}, false
}

// asCaller is a call with another caller: the caller that an app
// such as app.auth proved.
type asCaller struct {
	module.Call
	caller guard.Caller
}

// Caller returns the new caller.
func (c *asCaller) Caller() guard.Caller { return c.caller }

// Unwrap returns the call with the old caller.
func (c *asCaller) Unwrap() module.Call { return c.Call }

// Close closes the app instances.
func (d *Dialplan) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var errs []error
	for _, app := range d.apps {
		errs = append(errs, module.Close(app))
	}
	return errors.Join(errs...)
}

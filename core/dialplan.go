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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/module"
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
)

// ErrNoRoute tells that the dialplan has no route for a number.
var ErrNoRoute = errors.New("core: no route")

// Dialplan maps dialled numbers to apps. It implements module.Router.
// It has the local routes, for calls from authenticated users, and the
// incoming routes, for calls from trunks and trusted addresses. It is
// safe for concurrent use. SetRoutes changes the routes while calls
// run.
type Dialplan struct {
	tables atomic.Pointer[tables]

	mu   sync.Mutex            // for apps when SetRoutes loads an app
	apps map[string]module.App // one loaded instance for each app ID; it only grows
	host func(id string) module.Host

	calls callTable // the calls that run now
}

// tables are the routes of a dialplan at one time.
type tables struct {
	local    *table
	incoming *table // nil: incoming calls use local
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
//     "${EXTEN}" in the arguments becomes the dialled number.
//   - host: makes the host of an app instance; nil gives no host.
func NewDialplan(routes map[string]Target, host func(id string) module.Host) (*Dialplan, error) {
	return NewDialplanIn(routes, nil, host)
}

// NewDialplanIn is NewDialplan with separate routes for incoming calls.
//
//   - local: the routes for calls from authenticated users.
//   - incoming: the routes for calls from trunks and trusted addresses
//     (module.Call.Caller is not authenticated). nil uses local.
//   - host: makes the host of an app instance; nil gives no host.
func NewDialplanIn(local, incoming map[string]Target, host func(id string) module.Host) (*Dialplan, error) {
	d := &Dialplan{apps: make(map[string]module.App), host: host}
	if err := d.SetRoutes(local, incoming); err != nil {
		return nil, errors.Join(err, d.Close())
	}
	return d, nil
}

// SetRoutes replaces the routes. The calls that run keep their app.
// SetRoutes loads the apps that the new routes need and the dialplan
// does not have. The loaded apps stay loaded, so that an app with a
// socket or a worker pool does not start again. If an app does not
// load, the routes do not change.
//
//   - local: the routes for calls from authenticated users.
//   - incoming: the routes for calls from trunks and trusted
//     addresses. nil uses local.
func (d *Dialplan) SetRoutes(local, incoming map[string]Target) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, routes := range []map[string]Target{local, incoming} {
		for _, t := range routes {
			if err := d.loadApp(t.App); err != nil {
				return err
			}
		}
	}
	tb := &tables{local: newTable(local)}
	if incoming != nil {
		tb.incoming = newTable(incoming)
	}
	d.tables.Store(tb)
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

// Route runs the app of the route for dest. If there is no route, it
// rejects the call with cause 1 (unallocated number).
//
//   - call: the incoming call. A call from a caller that is not
//     authenticated uses the incoming routes.
//   - dest: the dialled number.
func (d *Dialplan) Route(ctx context.Context, call module.Call, dest string) error {
	t, ok := d.lookup(call, dest)
	if !ok {
		return errors.Join(fmt.Errorf("%w for %q", ErrNoRoute, dest), call.Hangup(ctx, CauseUnallocated))
	}
	args := make([]string, len(t.Args))
	for i, a := range t.Args {
		args[i] = strings.ReplaceAll(a, "${EXTEN}", dest)
	}
	d.mu.Lock()
	app := d.apps[t.App]
	d.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	caller := call.Caller()
	remove := d.calls.add(CallInfo{
		ID: call.ID(), From: caller.User, Trunk: caller.Trunk, Authenticated: caller.Authenticated,
		Dest: dest, App: t.App, Start: time.Now(),
	}, cancel)
	defer remove()
	return app.Run(ctx, call, args)
}

// lookup finds the target for a call in its table.
func (d *Dialplan) lookup(call module.Call, dest string) (Target, bool) {
	tbs := d.tables.Load()
	tb := tbs.local
	if tbs.incoming != nil && !call.Caller().Authenticated {
		tb = tbs.incoming
	}
	return tb.lookup(dest)
}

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

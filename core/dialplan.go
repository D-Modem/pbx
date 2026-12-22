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
// safe for concurrent use; do not change it after NewDialplan.
type Dialplan struct {
	local    *table
	incoming *table                // nil: incoming calls use local
	apps     map[string]module.App // one loaded instance for each app ID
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
	d := &Dialplan{local: newTable(local), apps: make(map[string]module.App)}
	if incoming != nil {
		d.incoming = newTable(incoming)
	}
	for _, routes := range []map[string]Target{local, incoming} {
		for _, t := range routes {
			if err := d.loadApp(t.App, host); err != nil {
				return nil, errors.Join(err, d.Close())
			}
		}
	}
	return d, nil
}

// loadApp loads one instance of an app, if the dialplan does not have
// one.
//
//   - id: the module ID of the app.
//   - host: makes the host of the instance; nil gives no host.
func (d *Dialplan) loadApp(id string, host func(id string) module.Host) error {
	if _, ok := d.apps[id]; ok {
		return nil
	}
	var h module.Host
	if host != nil {
		h = host(id)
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
	return d.apps[t.App].Run(ctx, call, args)
}

// lookup finds the target for a call in its table.
func (d *Dialplan) lookup(call module.Call, dest string) (Target, bool) {
	tb := d.local
	if d.incoming != nil && !call.Caller().Authenticated {
		tb = d.incoming
	}
	return tb.lookup(dest)
}

// Close closes the app instances.
func (d *Dialplan) Close() error {
	var errs []error
	for _, app := range d.apps {
		errs = append(errs, module.Close(app))
	}
	return errors.Join(errs...)
}

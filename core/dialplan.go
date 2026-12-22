// Package core joins the modules of D-PBX: it routes the calls that the
// channel drivers receive to dialplan applications.
//
// This first version has a static dialplan. Routes from the database,
// extension-to-extension calls and trunks come in the next phases
// (docs/details.md).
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

// Dialplan is a static map from dialled numbers to apps. It implements
// module.Router. It is safe for concurrent use; do not change it after
// NewDialplan.
type Dialplan struct {
	routes    map[string]Target     // the literal keys
	byPattern map[string]Target     // the pattern keys, without "_"
	patterns  []string              // the keys of byPattern, in match order
	apps      map[string]module.App // one loaded instance for each app ID
}

// NewDialplan loads one instance of each app that the routes use.
//
//   - routes: the dialled number (or SIP user) or pattern to its
//     target. A key that starts with "_" is a pattern (pattern.go).
//     "${EXTEN}" in the arguments becomes the dialled number.
//   - host: makes the host of an app instance; nil gives no host.
func NewDialplan(routes map[string]Target, host func(id string) module.Host) (*Dialplan, error) {
	d := &Dialplan{
		routes:    make(map[string]Target),
		byPattern: make(map[string]Target),
		apps:      make(map[string]module.App),
	}
	for k, t := range routes {
		if isPattern(k) {
			d.byPattern[k[1:]] = t
			d.patterns = append(d.patterns, k[1:])
		} else {
			d.routes[k] = t
		}
	}
	sortPatterns(d.patterns)
	for _, t := range routes {
		if _, ok := d.apps[t.App]; ok {
			continue
		}
		var h module.Host
		if host != nil {
			h = host(t.App)
		}
		m, err := module.Load(t.App, h)
		if err != nil {
			return nil, errors.Join(err, d.Close())
		}
		app, ok := m.(module.App)
		if !ok {
			return nil, errors.Join(fmt.Errorf("core: %s is not an app", t.App), module.Close(m), d.Close())
		}
		d.apps[t.App] = app
	}
	return d, nil
}

// Route runs the app of the route for dest. If there is no route, it
// rejects the call with cause 1 (unallocated number).
//
//   - call: the incoming call.
//   - dest: the dialled number.
func (d *Dialplan) Route(ctx context.Context, call module.Call, dest string) error {
	t, ok := d.lookup(dest)
	if !ok {
		return errors.Join(fmt.Errorf("%w for %q", ErrNoRoute, dest), call.Hangup(ctx, CauseUnallocated))
	}
	args := make([]string, len(t.Args))
	for i, a := range t.Args {
		args[i] = strings.ReplaceAll(a, "${EXTEN}", dest)
	}
	return d.apps[t.App].Run(ctx, call, args)
}

// lookup finds the target for a number: a literal key first, then the
// first pattern that matches.
func (d *Dialplan) lookup(dest string) (Target, bool) {
	if t, ok := d.routes[dest]; ok {
		return t, true
	}
	for _, p := range d.patterns {
		if match(p, dest) {
			return d.byPattern[p], true
		}
	}
	return Target{}, false
}

// Close closes the app instances.
func (d *Dialplan) Close() error {
	var errs []error
	for _, app := range d.apps {
		errs = append(errs, module.Close(app))
	}
	return errors.Join(errs...)
}

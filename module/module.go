// Package module is the module system of D-PBX.
//
// A module is a part of D-PBX that the core finds at start-up: a channel
// driver, a dialplan application or a background service. A tier 1
// module is Go code that is compiled into the binary. It registers
// itself in an init function:
//
//	func init() { module.Register(echoInfo) }
//
// The binary imports the modules that it contains (refer to
// cmd/dpbx/modules.go). Tier 2 modules (worker processes) and tier 3
// modules (scripts) use adapters that implement the same interfaces.
// Thus, the core does not know where a module runs.
package module

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Kind tells the core which capability interface a module implements.
type Kind string

// The module kinds. Each kind has one capability interface in caps.go.
const (
	KindChannel Kind = "channel" // makes and receives call legs (Channel)
	KindApp     Kind = "app"     // runs on a call (App)
	KindService Kind = "service" // runs in the background, with no call (Service)
)

// Info describes one module to the registry.
//
//   - ID: a unique name, "<kind>.<name>", for example "app.echo". The
//     configuration and the logs use this name.
//   - New: makes a new instance of the module. The core calls it one
//     time for each configured instance.
type Info struct {
	ID  string
	New func() Module
}

// Kind returns the kind part of the ID ("app" in "app.echo").
func (i Info) Kind() Kind {
	kind, _, _ := strings.Cut(i.ID, ".")
	return Kind(kind)
}

// Module is the interface that all modules implement. The capability
// interfaces (Channel, App, Service) and the optional lifecycle
// interfaces (Provisioner, Validator, Closer) add to it.
type Module interface {
	// ModuleInfo returns the registry entry of the module.
	ModuleInfo() Info
}

// registry holds the registered modules. Registration occurs in init
// functions, before main starts, but the lock makes tests and later
// (tier 2) registration safe.
var registry = struct {
	sync.RWMutex
	byID map[string]Info
}{byID: map[string]Info{}}

// Register adds a module to the registry.
//
//   - info: the module's entry. The ID must have the form
//     "<kind>.<name>" with a known kind, and New must not be nil.
//
// Register panics on an incorrect or duplicate entry, because this is
// a programming error that occurs at start-up.
func Register(info Info) {
	if err := check(info); err != nil {
		panic(err)
	}
	registry.Lock()
	defer registry.Unlock()
	if _, dup := registry.byID[info.ID]; dup {
		panic(fmt.Sprintf("module: %q is already registered", info.ID))
	}
	registry.byID[info.ID] = info
}

// check returns an error if an Info cannot go in the registry.
//
//   - info: the entry to examine.
func check(info Info) error {
	kind, name, ok := strings.Cut(info.ID, ".")
	if !ok || name == "" {
		return fmt.Errorf("module: ID %q must have the form <kind>.<name>", info.ID)
	}
	switch Kind(kind) {
	case KindChannel, KindApp, KindService:
	default:
		return fmt.Errorf("module: ID %q has an unknown kind %q", info.ID, kind)
	}
	if info.New == nil {
		return fmt.Errorf("module: %q has no New function", info.ID)
	}
	return nil
}

// Lookup returns the registered module with an ID.
//
//   - id: the module ID, for example "app.echo".
func Lookup(id string) (Info, bool) {
	registry.RLock()
	defer registry.RUnlock()
	info, ok := registry.byID[id]
	return info, ok
}

// List returns the registered modules of one kind, sorted by ID.
//
//   - kind: the kind to list. An empty kind lists all modules.
func List(kind Kind) []Info {
	registry.RLock()
	defer registry.RUnlock()
	out := make([]Info, 0, len(registry.byID))
	for _, info := range registry.byID {
		if kind == "" || info.Kind() == kind {
			out = append(out, info)
		}
	}
	slices.SortFunc(out, func(a, b Info) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// unregister removes a module. Only the tests use it.
//
//   - id: the module ID to remove.
func unregister(id string) {
	registry.Lock()
	defer registry.Unlock()
	delete(registry.byID, id)
}

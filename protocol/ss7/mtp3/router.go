package mtp3

import (
	"errors"
	"log/slog"
	"sync"

	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
)

// Link is one signalling link to the far end, for example an M3UA
// association (*m3ua.Association).
type Link interface {
	Send(d m3ua.ProtocolData) error
	State() m3ua.State
}

// User gets the messages of one user part. d.Data is valid only during
// the call: copy what you keep.
type User func(link string, d m3ua.ProtocolData)

// Router routes MTP3 messages between the user parts and the links. It
// is safe for concurrent use.
type Router struct {
	log *slog.Logger

	mu     sync.RWMutex
	local  uint32                // the local point code
	ni     uint8                 // the network indicator of sent messages
	links  map[string]*linkState // by name
	routes map[uint32][]string   // the links of each destination point code, in order
	def    []string              // the links of the default route
	users  map[uint8]User        // by service indicator
	stp    bool                  // transfer messages for other point codes
}

// linkState is a link and the destinations that it reported down.
type linkState struct {
	link Link
	down map[uint32]bool // the point codes of DUNA, until DAVA
}

// Errors of Send.
var (
	ErrNoRoute = errors.New("mtp3: no route to the destination")
)

// NewRouter makes a router.
//
//   - local: the local point code.
//   - ni: the network indicator: 0 international, 2 national.
func NewRouter(local uint32, ni uint8, log *slog.Logger) *Router {
	if log == nil {
		log = slog.Default()
	}
	return &Router{log: log, local: local, ni: ni, links: make(map[string]*linkState),
		routes: make(map[uint32][]string), users: make(map[uint8]User)}
}

// Local returns the local point code.
func (r *Router) Local() uint32 { return r.local }

// SetSTP turns the transfer of messages for other point codes on or
// off (a signal transfer point).
func (r *Router) SetSTP(on bool) {
	r.mu.Lock()
	r.stp = on
	r.mu.Unlock()
}

// AddLink adds or replaces a link, with the destinations that it
// reaches. A link with no destinations is on the default route.
func (r *Router) AddLink(name string, l Link, dpcs ...uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removeLocked(name)
	r.links[name] = &linkState{link: l, down: make(map[uint32]bool)}
	if len(dpcs) == 0 {
		r.def = append(r.def, name)
	}
	for _, pc := range dpcs {
		r.routes[pc] = append(r.routes[pc], name)
	}
}

// RemoveLink removes a link from the routes.
func (r *Router) RemoveLink(name string) {
	r.mu.Lock()
	r.removeLocked(name)
	r.mu.Unlock()
}

// removeLocked removes a link. r.mu is held.
func (r *Router) removeLocked(name string) {
	if _, ok := r.links[name]; !ok {
		return
	}
	delete(r.links, name)
	r.def = without(r.def, name)
	for pc, names := range r.routes {
		if names = without(names, name); len(names) == 0 {
			delete(r.routes, pc)
		} else {
			r.routes[pc] = names
		}
	}
}

// without returns names with one name removed.
func without(names []string, name string) []string {
	out := names[:0:0]
	for _, n := range names {
		if n != name {
			out = append(out, n)
		}
	}
	return out
}

// Register sets the user part of a service indicator, for example
// m3ua.SIISUP.
func (r *Router) Register(si uint8, u User) {
	r.mu.Lock()
	r.users[si] = u
	r.mu.Unlock()
}

// SetAvailable records a DUNA (false) or DAVA (true) of a link for a
// point code.
func (r *Router) SetAvailable(link string, pc uint32, available bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ls, ok := r.links[link]; ok {
		if available {
			delete(ls.down, pc)
		} else {
			ls.down[pc] = true
		}
	}
}

// Send sends a message of a user part from the local point code. The
// router sets OPC and NI.
func (r *Router) Send(d m3ua.ProtocolData) error {
	d.OPC, d.NI = r.local, r.ni
	return r.route(d, "")
}

// route sends a message on a link to its DPC. The SLS selects one of
// the usable links, so that the messages of one circuit keep their
// order.
//
//   - skip: a link not to use, the one that the message came from.
func (r *Router) route(d m3ua.ProtocolData, skip string) error {
	r.mu.RLock()
	names, ok := r.routes[d.DPC]
	if !ok {
		names = r.def
	}
	var usable []Link
	for _, n := range names {
		ls := r.links[n]
		if n != skip && ls.link.State() == m3ua.StateActive && !ls.down[d.DPC] {
			usable = append(usable, ls.link)
		}
	}
	r.mu.RUnlock()
	if len(usable) == 0 {
		return ErrNoRoute
	}
	return usable[int(d.SLS)%len(usable)].Send(d)
}

// Deliver handles a message that a link got: the user part of its
// service indicator gets a message for the local point code. With STP
// on, a message for another point code goes on; else it is dropped.
func (r *Router) Deliver(link string, d m3ua.ProtocolData) {
	r.mu.RLock()
	u, stp := r.users[d.SI], r.stp
	r.mu.RUnlock()
	if d.DPC != r.local {
		if !stp {
			r.log.Debug("mtp3: message for another point code dropped", "dpc", d.DPC, "link", link)
			return
		}
		if err := r.route(d, link); err != nil {
			r.log.Debug("mtp3: transfer", "dpc", d.DPC, "err", err)
		}
		return
	}
	if u == nil {
		r.log.Debug("mtp3: no user part", "si", d.SI, "link", link)
		return
	}
	u(link, d)
}

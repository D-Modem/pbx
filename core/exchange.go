package core

import (
	"context"
	"errors"
	"sync"

	"github.com/D-Modem/pbx/module"
)

// exchange holds the legs that apps offer (module.Exchange). Its zero
// value is ready to use.
type exchange struct {
	mu     sync.Mutex
	offers map[string]*offer
}

// offer is one entry of an exchange.
type offer struct {
	take func(by string) (module.Lent, bool)
}

// Offer offers a leg under an ID until withdraw (module.Exchange). A
// new offer under the same ID replaces the old one.
func (s *Switch) Offer(id string, take func(by string) (module.Lent, bool)) func() {
	e := &s.exchange
	o := &offer{take: take}
	e.mu.Lock()
	if e.offers == nil {
		e.offers = make(map[string]*offer)
	}
	e.offers[id] = o
	e.mu.Unlock()
	return func() {
		e.mu.Lock()
		if e.offers[id] == o {
			delete(e.offers, id)
		}
		e.mu.Unlock()
	}
}

// Take takes the leg that is offered under an ID (module.Exchange).
func (s *Switch) Take(id, by string) (module.Lent, bool) {
	e := &s.exchange
	e.mu.Lock()
	o := e.offers[id]
	e.mu.Unlock()
	if o == nil {
		return module.Lent{}, false
	}
	return o.take(by) // outside the lock: take waits for the app of the offer
}

// SetRouter sets the dialplan that routes a leg to a new number
// (module.Router), for a blind transfer.
//
//   - r: the dialplan; nil for none.
func (s *Switch) SetRouter(r module.Router) { s.router.Store(&r) }

// errNoRouter tells that the switch has no dialplan.
var errNoRouter = errors.New("core: no dialplan to route the call")

// Route routes a call through the dialplan (module.Router).
func (s *Switch) Route(ctx context.Context, call module.Call, dest string) error {
	if r := s.router.Load(); r != nil && *r != nil {
		return (*r).Route(ctx, call, dest)
	}
	return errNoRouter
}

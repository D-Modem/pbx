package core

import (
	"context"
	"errors"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// CauseRejected is the Q.850 cause of a call that the screen blocks.
const CauseRejected = 21

// ErrBlocked tells that the screen blocked a call.
var ErrBlocked = errors.New("core: the caller is blocked")

// Verdict is what a Screener decides for an incoming call.
type Verdict struct {
	Block bool // reject the call with CauseRejected
	// Context sends the call to this context in place of its own, for
	// example a menu that asks the caller to press 1. Empty: the call
	// keeps its context.
	Context string
	Name    string // a caller name to set, for example from CNAM; empty keeps the name
	Reason  string // why, for the log and the call record
}

// Screener checks incoming calls from trunks before the dialplan runs
// them: block lists, caller name lookup and STIR/SHAKEN.
type Screener interface {
	// Screen decides for one caller. It must return in a short time:
	// the caller waits.
	Screen(ctx context.Context, c guard.Caller) Verdict
}

// SetScreener sets the screen of incoming calls from trunks; nil turns
// it off. It is safe while calls run.
func (d *Dialplan) SetScreener(s Screener) {
	if s == nil {
		d.screener.Store(nil)
		return
	}
	d.screener.Store(&s)
}

// Screener returns the screen of incoming calls, or nil.
func (d *Dialplan) Screener() Screener {
	if s := d.screener.Load(); s != nil {
		return *s
	}
	return nil
}

// screen runs the screen on a call from a trunk. It returns the call
// with the new caller name, and the context to use.
func (d *Dialplan) screen(ctx context.Context, call module.Call, name string) (module.Call, string, error) {
	c := call.Caller()
	if c.Trunk == "" {
		return call, name, nil
	}
	caller := c.Name
	if s := d.screener.Load(); s != nil {
		v := (*s).Screen(ctx, c)
		if v.Block {
			return call, name, errors.Join(ErrBlocked, call.Hangup(ctx, CauseRejected))
		}
		if v.Name != "" {
			caller = v.Name
		}
		if v.Context != "" {
			name = v.Context
		}
	}
	// A CRM knows the callers better than CNAM.
	if l := d.names.Load(); l != nil {
		if n, ok := (*l).CallerName(ctx, c.User); ok {
			caller = n
		}
	}
	// The company phonebook knows the callers better than CNAM and the
	// CRM.
	if b := d.phonebook.Load(); b != nil && *b != nil {
		if n, ok := (*b).Name(c.User); ok {
			caller = n
		}
	}
	if caller != c.Name {
		c.Name = caller
		call = &asCaller{Call: call, caller: c}
	}
	return call, name, nil
}

// CallerLookup finds the caller names of calls from trunks, for
// example in a CRM.
type CallerLookup interface {
	// CallerName returns the name of the caller with the number, and
	// false if it does not know the number. It must return in a short
	// time: the caller waits.
	CallerName(ctx context.Context, number string) (string, bool)
}

// SetCallerLookup sets the caller name lookup of the calls from trunks;
// nil turns it off.
func (d *Dialplan) SetCallerLookup(l CallerLookup) {
	if l == nil {
		d.names.Store(nil)
		return
	}
	d.names.Store(&l)
}

// SetPhonebook sets the phonebook that gives the caller names of the
// calls from trunks. A name in the phonebook replaces the name of the
// trunk and of the screen.
//
//   - p: the phonebook; nil for none.
func (d *Dialplan) SetPhonebook(p module.Phonebook) {
	if p == nil {
		d.phonebook.Store(nil)
		return
	}
	d.phonebook.Store(&p)
}

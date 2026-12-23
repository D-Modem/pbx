package core

import (
	"context"
	"errors"

	"github.com/D-Modem/pbx/guard"
	"github.com/D-Modem/pbx/module"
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
	s := d.screener.Load()
	c := call.Caller()
	if s == nil || c.Trunk == "" {
		return call, name, nil
	}
	v := (*s).Screen(ctx, c)
	if v.Block {
		return call, name, errors.Join(ErrBlocked, call.Hangup(ctx, CauseRejected))
	}
	if v.Name != "" && v.Name != c.Name {
		c.Name = v.Name
		call = &asCaller{Call: call, caller: c}
	}
	if v.Context != "" {
		name = v.Context
	}
	return call, name, nil
}

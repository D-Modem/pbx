package core

import (
	"context"
	"github.com/D-Modem/pbx/module"
	"slices"
	"sync"
	"time"
)

// CallInfo describes a call that the dialplan routed and that has not
// ended.
type CallInfo struct {
	ID            string    // the call ID of the channel, for example the SIP Call-ID
	From          string    // the user or the caller ID
	Trunk         string    // the trunk of an incoming trunk call; empty if not
	Authenticated bool      // the caller is an authenticated user
	Context       string    // the dialplan context of the route
	Dest          string    // the dialled number
	App           string    // the app of the route
	Start         time.Time // when the route started
}

// activeCall is one entry of a callTable.
type activeCall struct {
	info     CallInfo
	cancel   context.CancelFunc
	redirect context.CancelCauseFunc // stops the app of the route with a *module.Goto
}

// callTable holds the active calls by call ID. Its zero value is ready
// to use.
type callTable struct {
	mu    sync.Mutex
	calls map[string]*activeCall
}

// add records a call and returns the function that removes it.
//
//   - info: the description of the call.
//   - cancel: ends the call; End calls it.
//   - redirect: stops the app of the route with a cause; Redirect
//     calls it.
func (t *callTable) add(info CallInfo, cancel context.CancelFunc, redirect context.CancelCauseFunc) (remove func()) {
	c := &activeCall{info: info, cancel: cancel, redirect: redirect}
	t.mu.Lock()
	if t.calls == nil {
		t.calls = make(map[string]*activeCall)
	}
	t.calls[info.ID] = c
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		if t.calls[info.ID] == c { // a newer call with the same ID stays
			delete(t.calls, info.ID)
		}
		t.mu.Unlock()
	}
}

// list returns the active calls, the oldest first.
func (t *callTable) list() []CallInfo {
	t.mu.Lock()
	out := make([]CallInfo, 0, len(t.calls))
	for _, c := range t.calls {
		out = append(out, c.info)
	}
	t.mu.Unlock()
	slices.SortFunc(out, func(a, b CallInfo) int { return a.Start.Compare(b.Start) })
	return out
}

// end stops the app of a call, and tells if the call was found.
func (t *callTable) end(id string) bool {
	t.mu.Lock()
	c, ok := t.calls[id]
	t.mu.Unlock()
	if ok {
		c.cancel()
	}
	return ok
}

// move stops the app of a call with a jump to a new route, and tells
// if the call was found.
func (t *callTable) move(id string, g *module.Goto) bool {
	t.mu.Lock()
	c, ok := t.calls[id]
	t.mu.Unlock()
	if ok {
		c.redirect(g)
	}
	return ok
}

// Calls returns the calls that run now, the oldest first.
func (d *Dialplan) Calls() []CallInfo { return d.calls.list() }

// EndCall stops the app of a call. The channel then hangs up the call.
// It tells if the call was found.
//
//   - id: the call ID, as Calls gives it.
func (d *Dialplan) EndCall(id string) bool { return d.calls.end(id) }

// Redirect moves a call to a new number: the app of the call stops,
// and the caller goes to the route of the number, as after a
// module.Goto. For example, an operator moves a caller from the
// reception to the phone of a user. The other leg of a bridge hangs
// up. It tells if the call was found.
//
//   - id: the call ID, as Calls gives it.
//   - context: the context of the number; empty keeps the context of
//     the call.
//   - exten: the number.
func (d *Dialplan) Redirect(id, context, exten string) bool {
	return d.calls.move(id, &module.Goto{Context: context, Exten: exten})
}

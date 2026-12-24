package sip

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"strings"
	"sync"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/module"
)

// The states and directions of a dialog in a dialog-info document
// (RFC 4235 section 4.1).
const (
	dlgEarly      = "early"      // rings
	dlgConfirmed  = "confirmed"  // in a call
	dlgTerminated = "terminated" // ended: the dialog leaves the document

	dirInitiator = "initiator" // the user called
	dirRecipient = "recipient" // the user was called
)

// dialogState is one call of a user, for the busy lamps and the line
// events.
type dialogState struct {
	direction string
	state     string
	peer      string // the caller ID, or the dialled number
	parent    string // the ID of the call in the dialplan
}

// presence keeps the calls of each local user.
type presence struct {
	mu       sync.Mutex
	users    map[string]map[string]dialogState // user, then Call-ID
	watchers map[int]func(module.LineEvent)    // the line watchers, by number
	next     int                               // the number of the next watcher
}

// lineStates maps the dialog states to the states of a LineEvent.
var lineStates = map[string]string{dlgEarly: module.LineRinging, dlgConfirmed: module.LineConnected, dlgTerminated: module.LineEnded}

// WatchLines calls f for each change of a call of a local user
// (module.LineEvents).
func (c *Channel) WatchLines(f func(module.LineEvent)) (stop func()) {
	p := &c.presence
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.watchers == nil {
		p.watchers = map[int]func(module.LineEvent){}
	}
	n := p.next
	p.next++
	p.watchers[n] = f
	return func() {
		p.mu.Lock()
		delete(p.watchers, n)
		p.mu.Unlock()
	}
}

// InCall tells if a user has a call that rings or is connected
// (module.LineState).
func (c *Channel) InCall(user string) bool {
	c.presence.mu.Lock()
	defer c.presence.mu.Unlock()
	return len(c.presence.users[user]) > 0
}

// setDialog changes the state of one call of a user and sends the new
// state to the phones that watch the user. dlgTerminated removes the
// call.
//
//   - user: the local user, for example "201" or "201@acme".
//   - id: the Call-ID of the call.
//   - d: the new state. With no peer and no parent, the call keeps the
//     ones that it has.
func (c *Channel) setDialog(user, id string, d dialogState) {
	p := &c.presence
	p.mu.Lock()
	if p.users == nil {
		p.users = map[string]map[string]dialogState{}
	}
	ds := p.users[user]
	old, had := ds[id]
	if d.peer == "" && d.parent == "" {
		d.peer, d.parent = old.peer, old.parent
	}
	if d.state == dlgTerminated {
		if !had {
			p.mu.Unlock()
			return // already ended
		}
		delete(ds, id)
		if len(ds) == 0 {
			delete(p.users, user)
		}
	} else {
		if ds == nil {
			ds = map[string]dialogState{}
			p.users[user] = ds
		}
		if had && old.state == d.state {
			p.mu.Unlock()
			return // no change
		}
		ds[id] = d
	}
	ev := module.LineEvent{User: user, ID: id, Parent: cmp.Or(d.parent, id), Peer: d.peer,
		Incoming: d.direction == dirRecipient, State: lineStates[d.state]}
	for _, f := range p.watchers {
		f(ev)
	}
	p.mu.Unlock()
	c.notifyWatchers(user)
}

// notifyWatchers sends the state of a user to each phone that watches
// it: the busy lamps (dialog) and presence.
func (c *Channel) notifyWatchers(user string) {
	c.notifyEvent(user, evDialog)
	c.notifyEvent(user, evPresence)
}

// dialogInfo returns the dialog-info document of a user (RFC 4235
// section 4): all its calls, with state "full". A user with no calls
// has no dialog elements: the lamp is off.
//
//   - version: the version of the document in its subscription.
func (c *Channel) dialogInfo(user string, version uint32) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" version="%d" state="full" entity="%s">`+"\n",
		version, xmlEscape(c.account(user)))
	c.presence.mu.Lock()
	for id, d := range c.presence.users[user] {
		fmt.Fprintf(&b, `<dialog id="%s" direction="%s"><state>%s</state></dialog>`+"\n", xmlEscape(id), d.direction, d.state)
	}
	c.presence.mu.Unlock()
	b.WriteString("</dialog-info>\n")
	return []byte(b.String())
}

// xmlEscape escapes a string for an XML attribute.
func xmlEscape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return strings.ReplaceAll(b.String(), `"`, "&#34;")
}

// callID returns the Call-ID of a request, or "" if it has none.
func callID(req *sip.Request) string {
	if h := req.CallID(); h != nil {
		return h.Value()
	}
	return ""
}

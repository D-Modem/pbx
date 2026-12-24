package sip

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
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

// dialogState is one call of a user, for the busy lamps.
type dialogState struct {
	direction string
	state     string
}

// presence keeps the calls of each local user.
type presence struct {
	mu    sync.Mutex
	users map[string]map[string]dialogState // user, then Call-ID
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
func (c *Channel) setDialog(user, id, direction, state string) {
	p := &c.presence
	p.mu.Lock()
	if p.users == nil {
		p.users = map[string]map[string]dialogState{}
	}
	ds := p.users[user]
	if state == dlgTerminated {
		if _, ok := ds[id]; !ok {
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
		if old, ok := ds[id]; ok && old.state == state {
			p.mu.Unlock()
			return // no change
		}
		ds[id] = dialogState{direction: direction, state: state}
	}
	p.mu.Unlock()
	c.notifyWatchers(user)
}

// notifyWatchers sends the state of a user to each dialog
// subscription that watches it.
func (c *Channel) notifyWatchers(user string) {
	c.mwi.mu.Lock()
	defer c.mwi.mu.Unlock()
	now := time.Now()
	for id, s := range c.mwi.subs {
		if now.After(s.expires) {
			delete(c.mwi.subs, id)
			continue
		}
		if s.event == evDialog && s.watched == user {
			s.cseq++
			body := c.dialogInfo(user, s.cseq-1)
			c.queueNotify(s, c.subNotify(s, s.cseq, "active;expires="+strconv.Itoa(int(time.Until(s.expires).Seconds())), body))
		}
	}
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

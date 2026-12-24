package sip

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/protocol/sdp"
)

// Shared line appearances (BroadSoft SCA): one user, for example 301,
// is a line on two or more phones. Each phone registers the user, and
// a call to the user rings all of them. The line has some appearances
// (line keys); each has a state. The phones subscribe to the
// "call-info" event of the user and show the state of each appearance
// on their keys. Before a phone calls out, it seizes an appearance
// with a "line-seize" subscription, so that two phones do not take the
// same key. A phone can take a held call of another phone with an
// INVITE that has a Replaces header (RFC 3891).

// The event packages of the shared lines.
const (
	evCallInfo  = "call-info"
	evLineSeize = "line-seize"
)

// The states of an appearance, as the phones know them.
const (
	scaIdle        = "idle"
	scaSeized      = "seized"      // a phone took the key to call out
	scaProgressing = "progressing" // a call out rings at the far end
	scaAlerting    = "alerting"    // a call in rings the phones
	scaActive      = "active"      // a call is connected
	scaHeld        = "held"        // a call is on hold: any phone can take it
)

// Limits of the appearances and of a seize.
const (
	defaultAppearances = 2   // when SharedLine.Appearances is 0
	maxAppearances     = 24  // the keys of the largest phones
	maxSeize           = 120 // seconds: a seize is short, the phone dials at once
	defaultSeize       = 15  // seconds, when the SUBSCRIBE has no Expires
)

// SharedLine is one entry of Config.SharedLines.
type SharedLine struct {
	// Appearances is the number of calls that the line can have at
	// the same time, one for each line key; default 2.
	Appearances int `json:"appearances"`
}

// appearance is one key of a shared line.
type appearance struct {
	state  string
	callID string    // the Call-ID of the call on the key, or a token of a call that rings
	owner  string    // the Contact of the phone that has the key; "" when all phones ring
	peer   string    // the far end of the call, for appearance-uri
	until  time.Time // the end of a seize
}

// sharedLines keeps the appearances of each shared line.
type sharedLines struct {
	mu    sync.Mutex
	lines map[string][]appearance // the user, then the appearances from index 1
}

// scaRef names one appearance of a call.
type scaRef struct {
	user   string
	index  int    // from 1
	callID string // the appearance belongs to the call only while it has this ID
}

// isShared tells if a user is a shared line.
func (c *Channel) isShared(user string) bool {
	_, ok := c.cfg.SharedLines[user]
	return ok
}

// appearances returns the appearances of a shared line. The caller
// holds c.sca.mu.
func (c *Channel) appearances(user string) []appearance {
	if c.sca.lines == nil {
		c.sca.lines = map[string][]appearance{}
	}
	a, ok := c.sca.lines[user]
	if !ok {
		n := c.cfg.SharedLines[user].Appearances
		a = make([]appearance, n)
		for i := range a {
			a[i].state = scaIdle
		}
		c.sca.lines[user] = a
	}
	now := time.Now()
	for i := range a {
		if a[i].state == scaSeized && now.After(a[i].until) {
			a[i] = appearance{state: scaIdle} // the phone did not call
		}
	}
	return a
}

// takeAppearance gives an appearance to a call and sends the new state
// to the phones. It returns false if no appearance is free.
//
//   - index: the appearance that the phone asks for, from 1; 0 for the
//     appearance that the phone seized, or else the first idle one.
//   - owner: the Contact of the phone; "" for a call that rings all
//     phones.
//   - state: the new state.
func (c *Channel) takeAppearance(user string, index int, owner, callID, peer, state string) (scaRef, bool) {
	c.sca.mu.Lock()
	a := c.appearances(user)
	free := func(i int) bool {
		return a[i].state == scaIdle || a[i].state == scaSeized && owner != "" && a[i].owner == owner
	}
	pick := -1
	switch {
	case index > 0 && index <= len(a) && free(index-1):
		pick = index - 1
	case index == 0:
		for i := range a {
			if a[i].state == scaSeized && owner != "" && a[i].owner == owner {
				pick = i
				break
			}
		}
		for i := 0; pick < 0 && i < len(a); i++ {
			if a[i].state == scaIdle {
				pick = i
			}
		}
	}
	if pick < 0 {
		c.sca.mu.Unlock()
		return scaRef{}, false
	}
	a[pick] = appearance{state: state, callID: callID, owner: owner, peer: peer}
	c.sca.mu.Unlock()
	c.notifyCallInfo(user)
	return scaRef{user: user, index: pick + 1, callID: callID}, true
}

// setAppearance changes the appearance of a call and sends the new
// state to the phones. It does nothing if the appearance has another
// call now, for example after another phone took the held call.
//
//   - state: the new state; scaIdle frees the appearance.
//   - owner: the phone that has the call now; "" keeps the owner.
//   - callID: the new ID of the call; "" keeps the ID.
//
// It returns the reference with the new ID.
func (c *Channel) setAppearance(r scaRef, state, owner, callID string) scaRef {
	if r.user == "" {
		return r
	}
	c.sca.mu.Lock()
	a := c.appearances(r.user)
	if r.index < 1 || r.index > len(a) || a[r.index-1].callID != r.callID {
		c.sca.mu.Unlock()
		return r
	}
	p := &a[r.index-1]
	switch {
	case state == scaIdle:
		*p = appearance{state: scaIdle}
	default:
		p.state = state
		if owner != "" {
			p.owner = owner
		}
		if callID != "" {
			p.callID, r.callID = callID, callID
		}
	}
	c.sca.mu.Unlock()
	c.notifyCallInfo(r.user)
	return r
}

// appearanceOf finds the appearance of a call by its Call-ID.
func (c *Channel) appearanceOf(callID string) (scaRef, bool) {
	if callID == "" || len(c.cfg.SharedLines) == 0 {
		return scaRef{}, false
	}
	c.sca.mu.Lock()
	defer c.sca.mu.Unlock()
	for user, a := range c.sca.lines {
		for i := range a {
			if a[i].callID == callID {
				return scaRef{user: user, index: i + 1, callID: callID}, true
			}
		}
	}
	return scaRef{}, false
}

// seize gives an appearance to a phone that will call out, until the
// end of the seize.
//
//   - index: the appearance that the phone asks for; 0 for the first
//     idle one.
//   - owner: the Contact of the phone.
//   - d: how long the seize lasts.
func (c *Channel) seize(user string, index int, owner string, d time.Duration) (int, bool) {
	c.sca.mu.Lock()
	a := c.appearances(user)
	pick := -1
	for i := range a {
		mine := a[i].state == scaSeized && a[i].owner == owner
		if (index == 0 || index == i+1) && (a[i].state == scaIdle || mine) {
			pick = i
			break
		}
	}
	if pick < 0 {
		c.sca.mu.Unlock()
		return 0, false
	}
	a[pick] = appearance{state: scaSeized, owner: owner, until: time.Now().Add(d)}
	c.sca.mu.Unlock()
	c.notifyCallInfo(user)
	// Free the key at the end of the seize if the phone did not call.
	time.AfterFunc(d, func() { c.notifyCallInfo(user) })
	return pick + 1, true
}

// release frees the appearance that a phone seized, if it did not
// call. A SUBSCRIBE with Expires 0 ends a seize.
func (c *Channel) release(user string, owner string) {
	c.sca.mu.Lock()
	a := c.appearances(user)
	changed := false
	for i := range a {
		if a[i].state == scaSeized && a[i].owner == owner {
			a[i], changed = appearance{state: scaIdle}, true
		}
	}
	c.sca.mu.Unlock()
	if changed {
		c.notifyCallInfo(user)
	}
}

// callInfo returns the Call-Info header value of a shared line: one
// entry for each appearance that is not idle, then one entry with
// index "*" for all the idle appearances.
func (c *Channel) callInfo(user string) string {
	host := c.eps[0].client.Hostname()
	c.sca.mu.Lock()
	a := c.appearances(user)
	var b strings.Builder
	idle := false
	for i := range a {
		if a[i].state == scaIdle {
			idle = true
			continue
		}
		fmt.Fprintf(&b, "<sip:%s>;appearance-index=%d;appearance-state=%s", host, i+1, a[i].state)
		if a[i].peer != "" {
			fmt.Fprintf(&b, ";appearance-uri=%q", a[i].peer)
		}
		b.WriteString(",")
	}
	c.sca.mu.Unlock()
	if idle {
		fmt.Fprintf(&b, "<sip:%s>;appearance-index=*;appearance-state=idle", host)
	}
	return strings.TrimSuffix(b.String(), ",")
}

// notifyCallInfo sends the state of a shared line to each phone that
// subscribed to its call-info event.
func (c *Channel) notifyCallInfo(user string) {
	info := c.callInfo(user)
	c.mwi.mu.Lock()
	defer c.mwi.mu.Unlock()
	now := time.Now()
	for id, s := range c.mwi.subs {
		if now.After(s.expires) {
			delete(c.mwi.subs, id)
			continue
		}
		if s.event == evCallInfo && s.watched == user {
			s.cseq++
			req := c.subNotify(s, s.cseq, "active;expires="+strconv.Itoa(int(time.Until(s.expires).Seconds())), nil)
			req.AppendHeader(sip.NewHeader("Call-Info", info))
			c.queueNotify(s, req)
		}
	}
}

// appearanceIndex reads the appearance-index parameter of the Call-Info
// header of a request; 0 if it has none.
func appearanceIndex(req *sip.Request) int {
	h := req.GetHeader("Call-Info")
	if h == nil {
		return 0
	}
	for p := range strings.SplitSeq(h.Value(), ";") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(p), "appearance-index="); ok {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// replacesID returns the Call-ID of the Replaces header of an INVITE
// (RFC 3891), or "" if it has none.
func replacesID(req *sip.Request) string {
	h := req.GetHeader("Replaces")
	if h == nil {
		return ""
	}
	id, _, _ := strings.Cut(strings.TrimSpace(h.Value()), ";")
	return id
}

// contactOf returns the Contact URI of a request, or "".
func contactOf(req *sip.Request) string {
	if h := req.Contact(); h != nil {
		return h.Address.String()
	}
	return ""
}

// checkSharedLines checks Config.SharedLines and sets the default
// number of appearances.
func (c *Config) checkSharedLines() error {
	for user, l := range c.SharedLines {
		switch {
		case l.Appearances == 0:
			l.Appearances = defaultAppearances
		case l.Appearances < 1 || l.Appearances > maxAppearances:
			return fmt.Errorf("shared line %s: appearances must be 1 to %d", user, maxAppearances)
		}
		c.SharedLines[user] = l
	}
	return nil
}

// refusal are the reason phrases of the refusals of sharedInvite.
var refusal = map[int]string{481: "Call/Transaction Does Not Exist", 486: "Busy Here"}

// sharedInvite gives an appearance to an INVITE from a phone of a
// shared line. An INVITE that replaces a held call of the line (with
// a Replaces header, or with the appearance-index of a held
// appearance, as BroadSoft phones do) takes the appearance of that
// call. Any other INVITE takes the appearance that the phone seized or
// asks for, or the first idle one.
//
//   - user: the shared line, as the phone logged in.
//   - replaces: the Call-ID of the Replaces header; "" for none.
//
// It returns the appearance, a function that gives a held call its
// appearance back if the retrieval fails (nil for a new call), the
// Call-ID of the call to retrieve ("" for a new call), and a SIP status
// to refuse the INVITE with (0 to accept it).
func (c *Channel) sharedInvite(req *sip.Request, user, replaces string) (scaRef, func(), string, int) {
	id, owner, index := callID(req), contactOf(req), appearanceIndex(req)
	if replaces == "" && index > 0 {
		c.sca.mu.Lock()
		a := c.appearances(user)
		if index <= len(a) && a[index-1].state == scaHeld {
			replaces = a[index-1].callID
		}
		c.sca.mu.Unlock()
	}
	if replaces != "" {
		r, ok := c.appearanceOf(replaces)
		if !ok || r.user != user {
			return scaRef{}, nil, "", 481 // RFC 3891 section 3: no such dialog
		}
		r, undo := c.retarget(r, owner, id)
		return r, undo, replaces, 0
	}
	r, ok := c.takeAppearance(user, index, owner, id, req.Recipient.String(), scaProgressing)
	if !ok {
		return scaRef{}, nil, "", 486
	}
	return r, nil, "", 0
}

// retarget moves an appearance to a new call of another phone, which
// takes the call on it. It returns the new reference and a function
// that puts the old call back on the appearance, if the new call did
// not get it.
//
//   - owner: the Contact of the new phone.
//   - callID: the Call-ID of the new call.
func (c *Channel) retarget(r scaRef, owner, callID string) (scaRef, func()) {
	c.sca.mu.Lock()
	a := c.appearances(r.user)
	p := &a[r.index-1]
	old := *p
	p.owner, p.callID = owner, callID
	c.sca.mu.Unlock()
	next := scaRef{user: r.user, index: r.index, callID: callID}
	return next, func() {
		c.sca.mu.Lock()
		a := c.appearances(r.user)
		if a[r.index-1].callID == callID {
			a[r.index-1] = old
		}
		c.sca.mu.Unlock()
		c.notifyCallInfo(r.user)
	}
}

// isHold tells if a re-INVITE offer puts the call on hold: the phone
// will not receive (RFC 3264 section 8.4), or it gives the address
// 0.0.0.0 (RFC 2543).
func isHold(offer *sdp.Session) bool {
	if offer == nil {
		return false
	}
	return offer.SendRecv == "sendonly" || offer.SendRecv == "inactive" || offer.Addr.Addr().IsUnspecified()
}

// holdAppearance shows a hold or a resume of a call of a shared line
// on its appearance.
//
//   - id: the Call-ID of the re-INVITE.
//   - offer: the offer of the re-INVITE; nil for none.
func (c *Channel) holdAppearance(id string, offer *sdp.Session) {
	if offer == nil {
		return
	}
	r, ok := c.appearanceOf(id)
	if !ok {
		return
	}
	state := scaActive
	if isHold(offer) {
		state = scaHeld
	}
	c.setAppearance(r, state, "", "")
}

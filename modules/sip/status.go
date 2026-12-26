package sip

import (
	"context"
	"encoding/xml"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/module"
)

// Presence (RFC 3856): a phone or a softphone subscribes to the
// "presence" event of another user and gets a PIDF document (RFC 3863)
// at each change. A user sets a status with PUBLISH (RFC 3903), for
// example "Away" or "In a meeting". D-PBX also makes a status from what
// it knows: offline when no phone is registered, on the phone during a
// call, and do not disturb from the DND feature.

// evPresence is the event package of presence.
const evPresence = "presence"

// pidfType is the content type of a presence document.
const pidfType = "application/pidf+xml"

// maxPublish is the longest time that a published status lasts, in
// seconds. The phone refreshes it before the end.
const maxPublish = 3600

// The basic states of a PIDF tuple.
const (
	basicOpen   = "open"   // the user can take calls and messages
	basicClosed = "closed" // the user cannot: no phone is registered
)

// The notes of the statuses that D-PBX makes.
const (
	noteOffline   = "Offline"
	noteOnPhone   = "On the phone"
	noteDND       = "Do not disturb"
	noteAvailable = "Available"
)

// published is the status that a user set with PUBLISH.
type published struct {
	basic   string
	note    string
	etag    string // the entity tag of the publication (RFC 3903 section 4)
	expires time.Time
}

// statuses keeps the published status of each user.
type statuses struct {
	mu sync.Mutex
	by map[string]published
}

// pidf is the part of a PIDF document that D-PBX reads.
type pidf struct {
	Tuples []struct {
		Basic string `xml:"status>basic"`
		Note  string `xml:"note"`
	} `xml:"tuple"`
	Notes []string `xml:"note"`
}

// parsePIDF reads the basic state and the note of a PIDF document. The
// first tuple gives the state, and its note or the note of the document
// gives the text.
func parsePIDF(body []byte) (basic, note string, err error) {
	var doc pidf
	if err := xml.Unmarshal(body, &doc); err != nil {
		return "", "", err
	}
	if len(doc.Tuples) == 0 {
		return "", "", fmt.Errorf("sip: the presence document has no tuple")
	}
	t := doc.Tuples[0]
	basic, note = strings.TrimSpace(t.Basic), strings.TrimSpace(t.Note)
	if basic != basicOpen && basic != basicClosed {
		return "", "", fmt.Errorf("sip: the basic state %q is not open or closed", basic)
	}
	if note == "" && len(doc.Notes) > 0 {
		note = strings.TrimSpace(doc.Notes[0])
	}
	return basic, note, nil
}

// statusOf returns the status of a user. The status that D-PBX knows
// comes before the published one: offline, then on the phone, then do
// not disturb.
func (c *Channel) statusOf(user string) (basic, note string) {
	if _, ok := c.binding(user); !ok {
		return basicClosed, noteOffline
	}
	if c.InCall(user) {
		return basicOpen, noteOnPhone
	}
	if c.features != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		f, err := c.features.UserFeatures(ctx, user)
		cancel()
		if err == nil && f.DND {
			return basicOpen, noteDND
		}
	}
	c.status.mu.Lock()
	p, ok := c.status.by[user]
	c.status.mu.Unlock()
	if ok && time.Now().Before(p.expires) {
		if p.note == "" && p.basic == basicOpen {
			p.note = noteAvailable
		}
		return p.basic, p.note
	}
	return basicOpen, noteAvailable
}

// presenceDoc returns the PIDF document of a user.
func (c *Channel) presenceDoc(user string) []byte {
	basic, note := c.statusOf(user)
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
		`<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="%s">`+"\n"+
		`<tuple id="dpbx"><status><basic>%s</basic></status><note>%s</note></tuple>`+"\n"+
		"</presence>\n", xmlEscape(c.account(user)), basic, xmlEscape(note))
}

// onPublish handles PUBLISH (RFC 3903) of the presence event: a user
// sets its own status. A PUBLISH with no body and a SIP-If-Match
// header refreshes or, with Expires 0, removes a status.
func (c *Channel) onPublish(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	ip := sourceIP(req)
	if !c.admit(req, tx, ip) {
		return
	}
	if ep.noRegister {
		c.respond(req, tx, 403, "Forbidden")
		return
	}
	if ev := req.GetHeader("Event"); ev == nil || !strings.EqualFold(strings.TrimSpace(strings.Split(ev.Value(), ";")[0]), evPresence) {
		c.respond(req, tx, 489, "Bad Event", sip.NewHeader("Allow-Events", allowEvents))
		return
	}
	user, ok := c.authorize(req, tx, ip, false)
	if !ok {
		return
	}
	if to := req.To(); to == nil || qualify(to.Address.User, c.requestTenant(req)) != user {
		c.respond(req, tx, 403, "Forbidden") // only the own status
		return
	}
	expires := maxPublish
	if h := req.GetHeader("Expires"); h != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(h.Value())); err == nil && v >= 0 {
			expires = min(v, maxPublish)
		}
	}
	var match string
	if h := req.GetHeader("SIP-If-Match"); h != nil {
		match = strings.TrimSpace(h.Value())
	}

	c.status.mu.Lock()
	if c.status.by == nil {
		c.status.by = map[string]published{}
	}
	old, has := c.status.by[user]
	has = has && time.Now().Before(old.expires)
	p := old
	switch {
	case match != "" && (!has || old.etag != match):
		c.status.mu.Unlock()
		c.respond(req, tx, 412, "Conditional Request Failed") // RFC 3903 section 6
		return
	case len(req.Body()) == 0 && match == "":
		c.status.mu.Unlock()
		c.respond(req, tx, 400, "Bad Request") // a refresh names its publication
		return
	case len(req.Body()) > 0:
		basic, note, err := parsePIDF(req.Body())
		if err != nil {
			c.status.mu.Unlock()
			c.respond(req, tx, 400, "Bad Request")
			return
		}
		p.basic, p.note = basic, note
	}
	p.etag = sip.GenerateTagN(12)
	p.expires = time.Now().Add(time.Duration(expires) * time.Second)
	if expires == 0 {
		delete(c.status.by, user)
	} else {
		c.status.by[user] = p
	}
	c.status.mu.Unlock()

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	res.AppendHeader(sip.NewHeader("SIP-ETag", p.etag))
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	if err := tx.Respond(res); err != nil {
		c.log.Debug("sip: respond to PUBLISH", "err", err)
	}
	c.log.Info("sip: publish", "user", user, "basic", p.basic, "note", p.note, "expires", expires)
	c.notifyEvent(user, evPresence)
	if expires > 0 {
		// Tell the watchers again when the status ends, if the phone
		// does not refresh it.
		time.AfterFunc(time.Duration(expires)*time.Second+time.Second, func() { c.notifyEvent(user, evPresence) })
	}
}

// notifyEvent sends the state of a user to each subscription of an
// event that watches the user: the dialog-info document for the busy
// lamps, or the PIDF document for presence.
func (c *Channel) notifyEvent(user, event string) {
	var body func(s *mwiSub) []byte
	switch event {
	case evDialog:
		body = func(s *mwiSub) []byte { return c.dialogInfo(user, s.cseq-1) }
	case evPresence:
		if h := c.chatHook.Load(); h != nil {
			h.Presence(user)
		}
		// Most users have no watcher. The document can read the user
		// settings, so it is made outside the lock of the subscriptions.
		if !c.watched(user, event) {
			return
		}
		doc := c.presenceDoc(user)
		body = func(*mwiSub) []byte { return doc }
	default:
		return
	}
	c.mwi.mu.Lock()
	defer c.mwi.mu.Unlock()
	now := time.Now()
	for id, s := range c.mwi.subs {
		if now.After(s.expires) {
			delete(c.mwi.subs, id)
			continue
		}
		if s.event == event && s.watched == user {
			s.cseq++
			c.queueNotify(s, c.subNotify(s, s.cseq, "active;expires="+strconv.Itoa(int(time.Until(s.expires).Seconds())), body(s)))
		}
	}
}

// watched tells if a subscription of an event watches a user.
func (c *Channel) watched(user, event string) bool {
	c.mwi.mu.Lock()
	defer c.mwi.mu.Unlock()
	for _, s := range c.mwi.subs {
		if s.event == event && s.watched == user {
			return true
		}
	}
	return false
}

// Status returns the presence of a user, as a watcher sees it: the
// basic state ("open" or "closed") and the note.
func (c *Channel) Status(user string) (basic, note string) { return c.statusOf(user) }

// SetStatus sets the published status of a user, as a PUBLISH does,
// for example from the user portal.
//
//   - basic: basicOpen or basicClosed.
//   - note: the text of the status; "" removes the status.
//   - d: how long the status lasts. A PUBLISH of the phone can
//     replace it before the end.
func (c *Channel) SetStatus(user, basic, note string, d time.Duration) {
	c.status.mu.Lock()
	if c.status.by == nil {
		c.status.by = map[string]published{}
	}
	if note == "" || d <= 0 {
		delete(c.status.by, user)
	} else {
		c.status.by[user] = published{basic: basic, note: note, etag: sip.GenerateTagN(12), expires: time.Now().Add(d)}
	}
	c.status.mu.Unlock()
	c.notifyEvent(user, evPresence)
	if d > 0 {
		time.AfterFunc(d+time.Second, func() { c.notifyEvent(user, evPresence) })
	}
}

// Rooms returns the chat rooms that a user is a member of, sorted.
func (c *Channel) Rooms(user string) []string {
	var out []string
	for room, members := range c.cfg.ChatRooms {
		if slices.Contains(members, user) {
			out = append(out, room)
		}
	}
	slices.Sort(out)
	return out
}

// Chat sends a text message from a local user to another user of its
// tenant or to a chat room, for example from the user portal. The
// message goes to the phone, or waits in the message store.
//
//   - from, name: the sender and its display name.
//   - to: the number of a user or the name of a room, without the
//     tenant.
//
// It returns an error if the message did not go and does not wait.
func (c *Channel) Chat(ctx context.Context, from, name, to, text string) error {
	if len(text) > maxMessage {
		return fmt.Errorf("sip: the message has %d bytes; the limit is %d", len(text), maxMessage)
	}
	target := qualify(to, tenantOfUser(from))
	ctx, cancel := context.WithTimeout(ctx, textTimeout)
	defer cancel()
	var code int
	var reason string
	switch members, room := c.cfg.ChatRooms[target]; {
	case room:
		code, reason = c.toRoom(ctx, from, name, target, "", members, []byte(text))
	default:
		if _, known := (*c.users.Load())[target]; !known {
			// A contact of the chat bridge, for example "mx_alice_example.org".
			if c.inboxes != nil && c.inboxes.TakeText(to, module.Text{From: from, Name: name, To: to, Body: text, ReplyTo: "sip:" + from}) {
				return nil
			}
			return fmt.Errorf("%w: no user %q", module.ErrNoText, to)
		}
		code, reason = c.relayOrHold(ctx, from, name, target, "", []byte(text))
	}
	c.log.Info("sip: message from the portal", "from", from, "to", target, "status", code)
	if code/100 != 2 {
		return fmt.Errorf("sip: %d %s", code, reason)
	}
	return nil
}

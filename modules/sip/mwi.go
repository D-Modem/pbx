package sip

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
)

// mwiMaxExpires is the longest message waiting subscription.
const mwiMaxExpires = 3600

// counter gives the voicemail counts of a user (the core switch).
type counter interface {
	MessageCounts(user string) (newMsgs, oldMsgs int, ok bool)
}

// mwiSub is one SUBSCRIBE dialog: message-summary (RFC 3842) of the
// user's own box, or dialog (RFC 4235) of a watched user for a busy
// lamp.
type mwiSub struct {
	ep       *endpoint // the SIP socket of the subscription
	event    string    // evMWI, evDialog, evPresence, evCallInfo or evLineSeize
	user     string    // the user that subscribed
	watched  string    // the user whose state the NOTIFY gives
	callID   string
	localTag string
	remote   sip.FromHeader // the From of the SUBSCRIBE: the To of each NOTIFY
	contact  sip.Uri        // the Contact of the phone: the request URI
	dest     string         // the address of the phone
	expires  time.Time
	cseq     uint32

	// queue holds the NOTIFY requests that wait for the one in transit.
	// sending is true while a goroutine sends them. Thus the phone gets
	// the states in order (RFC 6665 section 4.2.2). c.mwi.mu protects
	// both.
	queue   []*sip.Request
	sending bool
}

// The event packages of SUBSCRIBE.
const (
	evMWI    = "message-summary"
	evDialog = "dialog"
)

// allowEvents is the Allow-Events header of D-PBX.
const allowEvents = evMWI + ", " + evDialog + ", " + evPresence + ", " + evCallInfo + ", " + evLineSeize + ", " + evFeature

// contentTypes are the body types of the NOTIFY of each event package.
var contentTypes = map[string]string{evMWI: "application/simple-message-summary", evDialog: "application/dialog-info+xml", evPresence: pidfType}

// mwiSubs holds the subscriptions, by Call-ID.
type mwiSubs struct {
	mu   sync.Mutex
	subs map[string]*mwiSub
}

// summary is the body of a message-summary NOTIFY (RFC 3842 section
// 5.2).
func summary(account string, newMsgs, oldMsgs int) []byte {
	waiting := "no"
	if newMsgs > 0 {
		waiting = "yes"
	}
	return fmt.Appendf(nil, "Messages-Waiting: %s\r\nMessage-Account: %s\r\nVoice-Message: %d/%d (0/0)\r\n",
		waiting, account, newMsgs, oldMsgs)
}

// account returns the message account URI of a user.
func (c *Channel) account(user string) string {
	if name, t, ok := strings.Cut(user, "@"); ok {
		if tc := c.tenants.byName[t]; tc != nil {
			return "sip:" + name + "@" + tc.Domain
		}
	}
	return "sip:" + user + "@" + c.eps[0].contactHost()
}

// accountURI returns the address of a user as its phone knows it: the
// user name at the tenant domain for a user of a tenant, else at the
// host of the endpoint.
func (c *Channel) accountURI(ep *endpoint, user string) sip.Uri {
	if name, t, ok := strings.Cut(user, "@"); ok {
		if tc := c.tenants.byName[t]; tc != nil {
			return sip.Uri{Scheme: "sip", User: name, Host: tc.Domain}
		}
	}
	return sip.Uri{Scheme: "sip", User: user, Host: ep.contactHost()}
}

// SetMessageWaiting tells the phone of a user its voicemail counts
// (module.MessageWaiting). Phones that subscribed get a NOTIFY in their
// subscription. A registered phone with no subscription gets an
// unsolicited NOTIFY, which most phones and ATAs accept.
func (c *Channel) SetMessageWaiting(user string, newMsgs, oldMsgs int) {
	body := summary(c.account(user), newMsgs, oldMsgs)
	subscribed := false
	c.mwi.mu.Lock()
	now := time.Now()
	for id, s := range c.mwi.subs {
		if now.After(s.expires) {
			delete(c.mwi.subs, id)
			continue
		}
		if s.event == evMWI && s.user == user {
			subscribed = true
			s.cseq++
			c.queueNotify(s, c.subNotify(s, s.cseq, "active;expires="+strconv.Itoa(int(time.Until(s.expires).Seconds())), body))
		}
	}
	c.mwi.mu.Unlock()
	if subscribed {
		return
	}
	b, ok := c.reg.get(user)
	if !ok {
		return
	}
	var contact sip.Uri
	if err := sip.ParseUri(b.Contact, &contact); err != nil {
		return
	}
	ep := c.endpointNamed(b.Network)
	req := c.outNotify(ep, user, b, contact)
	notifyHeaders(req, evMWI, "active", body)
	go c.sendNotify(ep, req)
}

// outNotify builds a NOTIFY with no dialog to the phone of a user.
//
//   - ep: the endpoint of the network of the phone.
//   - b: the binding of the phone.
//   - contact: the parsed Contact of the binding.
func (c *Channel) outNotify(ep *endpoint, user string, b Binding, contact sip.Uri) *sip.Request {
	return c.outRequest(sip.NOTIFY, ep, user, b, contact)
}

// outRequest builds a request with no dialog to a registered phone,
// from the account of the user.
//
//   - method: the SIP method, for example sip.INFO.
func (c *Channel) outRequest(method sip.RequestMethod, ep *endpoint, user string, b Binding, contact sip.Uri) *sip.Request {
	req := sip.NewRequest(method, contact)
	from := &sip.FromHeader{Address: c.accountURI(ep, user)}
	from.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(from)
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: from.Address.User, Host: contact.Host, Port: contact.Port}})
	req.SetDestination(b.Source)
	return req
}

// notifyHeaders adds the event headers and the body of a NOTIFY.
//
//   - event: evMWI or evDialog.
//   - state: the value of Subscription-State.
func notifyHeaders(req *sip.Request, event, state string, body []byte) {
	req.AppendHeader(sip.NewHeader("Event", event))
	req.AppendHeader(sip.NewHeader("Subscription-State", state))
	if len(body) > 0 {
		req.AppendHeader(sip.NewHeader("Content-Type", contentTypes[event]))
	}
	req.SetBody(body)
}

// subNotify builds a NOTIFY in the dialog of a subscription.
func (c *Channel) subNotify(s *mwiSub, cseq uint32, state string, body []byte) *sip.Request {
	req := sip.NewRequest(sip.NOTIFY, s.contact)
	from := &sip.FromHeader{Address: c.accountURI(s.ep, s.watched)}
	from.Params.Add("tag", s.localTag)
	req.AppendHeader(from)
	to := s.remote
	req.AppendHeader(&sip.ToHeader{DisplayName: to.DisplayName, Address: to.Address, Params: to.Params.Clone()})
	callID := sip.CallIDHeader(s.callID)
	req.AppendHeader(&callID)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: sip.NOTIFY})
	req.AppendHeader(s.ep.contactHeader())
	notifyHeaders(req, s.event, state, body)
	req.SetDestination(s.dest)
	return req
}

// sendNotify sends a NOTIFY and logs a failure.
func (c *Channel) sendNotify(ep *endpoint, req *sip.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := ep.client.Do(ctx, req)
	switch {
	case err != nil:
		c.log.Debug("sip: NOTIFY", "to", req.Recipient.String(), "err", err)
	case res != nil && !res.IsSuccess():
		c.log.Debug("sip: NOTIFY", "to", req.Recipient.String(), "status", res.StatusCode)
	}
}

// queueNotify sends a NOTIFY of a subscription after the NOTIFY
// requests before it. Thus a fast change of state, for example ringing
// and then answered, does not arrive at the phone in the wrong order.
// The caller holds c.mwi.mu.
//
//   - s: the subscription.
//   - req: the NOTIFY.
func (c *Channel) queueNotify(s *mwiSub, req *sip.Request) {
	s.queue = append(s.queue, req)
	if s.sending {
		return
	}
	s.sending = true
	go func() {
		for {
			c.mwi.mu.Lock()
			if len(s.queue) == 0 {
				s.sending = false
				c.mwi.mu.Unlock()
				return
			}
			next := s.queue[0]
			s.queue[0] = nil
			s.queue = s.queue[1:]
			c.mwi.mu.Unlock()
			c.sendNotify(s.ep, next)
		}
	}()
}

// notifyRegistered sends the counts to a phone that just registered,
// so that its lamp is right after a restart of either side.
func (c *Channel) notifyRegistered(user string) {
	cn := c.counts.Load()
	if cn == nil {
		return
	}
	if n, o, ok := (*cn).MessageCounts(user); ok {
		c.SetMessageWaiting(user, n, o)
	}
}

// onSubscribe handles SUBSCRIBE (RFC 6665) for message-summary (RFC
// 3842), dialog (RFC 4235), presence (RFC 3856, status.go), call-info
// and line-seize of a shared line (sca.go), and the DND and forward
// keys (as-feature-event, featureevent.go). The user must log in. A user can subscribe only to its
// own box, to the dialogs of the users of its own tenant, and to its
// own shared line. Other event packages get 489.
func (c *Channel) onSubscribe(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	ip := sourceIP(req)
	if !c.admit(req, tx, ip) {
		return
	}
	if ep.noRegister {
		c.respond(req, tx, 403, "Forbidden") // no phones on this network
		return
	}
	var event string
	if ev := req.GetHeader("Event"); ev != nil {
		event = strings.ToLower(strings.TrimSpace(strings.Split(ev.Value(), ";")[0]))
	}
	switch event {
	case evMWI, evDialog, evPresence, evCallInfo, evLineSeize:
	case evFeature:
		if c.features == nil {
			c.respond(req, tx, 489, "Bad Event", sip.NewHeader("Allow-Events", allowEvents))
			return
		}
	default:
		c.respond(req, tx, 489, "Bad Event", sip.NewHeader("Allow-Events", allowEvents))
		return
	}
	user, ok := c.authorize(req, tx, ip, false)
	if !ok {
		return
	}
	to := req.To()
	if to == nil {
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	watched := qualify(to.Address.User, c.requestTenant(req))
	switch {
	case event == evMWI && watched != user && to.Address.User != "":
		c.respond(req, tx, 403, "Forbidden") // only the own box
		return
	case event == evMWI || event == evFeature:
		watched = user // the own settings only
	case event == evCallInfo || event == evLineSeize:
		// A phone of a shared line logs in as the line.
		if watched != user || !c.isShared(user) {
			c.respond(req, tx, 403, "Forbidden")
			return
		}
	case tenantOfUser(watched) != tenantOfUser(user):
		c.respond(req, tx, 403, "Forbidden") // a user of another tenant
		return
	default:
		if _, known := (*c.users.Load())[watched]; !known {
			c.respond(req, tx, 404, "Not Found")
			return
		}
	}
	expires, longest := mwiMaxExpires, mwiMaxExpires
	if event == evLineSeize {
		expires, longest = defaultSeize, maxSeize
	}
	if h := req.GetHeader("Expires"); h != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(h.Value())); err == nil && v >= 0 {
			expires = min(v, longest)
		}
	}
	contact := req.Contact()
	from := req.From()
	if contact == nil || from == nil {
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	seized := 0 // the appearance of a line-seize
	if event == evLineSeize {
		owner := contact.Address.String()
		if expires == 0 {
			c.release(user, owner)
		} else if seized, ok = c.seize(user, appearanceIndex(req), owner, time.Duration(expires)*time.Second); !ok {
			c.respond(req, tx, 403, "Forbidden") // the key has a call, or no key is free
			return
		}
	}

	id := req.CallID().Value()
	c.mwi.mu.Lock()
	if c.mwi.subs == nil {
		c.mwi.subs = make(map[string]*mwiSub)
	}
	s, ok := c.mwi.subs[id]
	if !ok {
		s = &mwiSub{ep: ep, event: event, user: user, watched: watched, callID: id, localTag: sip.GenerateTagN(16), remote: sip.FromHeader{DisplayName: from.DisplayName, Address: from.Address, Params: from.Params.Clone()}}
	}
	s.contact, s.dest = contact.Address, req.Source()
	s.expires = time.Now().Add(time.Duration(expires) * time.Second)
	if expires == 0 {
		delete(c.mwi.subs, id)
	} else {
		c.mwi.subs[id] = s
	}
	s.cseq++
	cseq := s.cseq
	c.mwi.mu.Unlock()
	if event == evFeature && len(req.Body()) > 0 && expires > 0 {
		// A press of the DND or forward key of the phone.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		c.applyFeature(ctx, user, req.Body())
		cancel()
	}

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	if to := res.To(); to != nil {
		if _, has := to.Params.Get("tag"); !has {
			to.Params.Add("tag", s.localTag)
		}
	}
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	res.AppendHeader(ep.contactHeader())
	if err := tx.Respond(res); err != nil {
		c.log.Debug("sip: respond to SUBSCRIBE", "err", err)
		return
	}

	// The first NOTIFY gives the state at once (RFC 6665 section 4.2.1.2).
	state := "active;expires=" + strconv.Itoa(expires)
	if expires == 0 {
		state = "terminated;reason=timeout"
	}
	var body []byte
	var info string   // the Call-Info header of a shared line
	var rest [][]byte // the forward states of as-feature-event
	switch event {
	case evMWI:
		n, o := 0, 0
		if cn := c.counts.Load(); cn != nil {
			n, o, _ = (*cn).MessageCounts(user)
		}
		body = summary(c.account(user), n, o)
	case evDialog:
		body = c.dialogInfo(watched, cseq-1)
	case evPresence:
		body = c.presenceDoc(watched)
	case evFeature:
		if st := c.featureState(user); len(st) > 0 {
			body, rest = st[0], st[1:]
		}
	case evCallInfo:
		info = c.callInfo(watched)
	case evLineSeize:
		if seized > 0 {
			info = fmt.Sprintf("<sip:%s>;appearance-index=%d;appearance-state=%s", ep.contactHost(), seized, scaSeized)
		}
	}
	first := c.subNotify(s, cseq, state, body)
	if info != "" {
		first.AppendHeader(sip.NewHeader("Call-Info", info))
	}
	c.mwi.mu.Lock()
	c.queueNotify(s, first)
	c.mwi.mu.Unlock()
	if expires > 0 {
		c.queueFeatureState(s, state, rest)
	}
	c.log.Info("sip: subscribe", "event", event, "user", user, "watched", watched, "expires", expires)
}

// errNotRegistered tells that a user has no registered phone.
var errNotRegistered = errors.New("sip: the user is not registered")

// Notify sends a NOTIFY with no dialog and no body to the registered
// phone of a user, for example "check-sync" to make a phone read its
// configuration again. It goes out on the network that the phone
// registered on.
//
//   - user: the SIP user of the phone.
//   - event: the value of the Event header.
//
// It returns an error if the user is not registered, or if the phone
// does not answer with 2xx.
func (c *Channel) Notify(ctx context.Context, user, event string) error {
	return c.PhoneRequest(ctx, user, PhoneMessage{Method: "NOTIFY", Event: event})
}

// PhoneMessage is a request with no dialog to a registered phone.
type PhoneMessage struct {
	Method      string // "NOTIFY" or "INFO"
	Event       string // the Event header of a NOTIFY
	ContentType string // the type of Body; empty for no body
	Body        []byte
}

// PhoneRequest sends a request with no dialog to the registered phone
// of a user, for example a NOTIFY "talk" or an INFO with uaCSTA XML
// (service/phonectl). It goes out on the network that the phone
// registered on.
//
//   - user: the SIP user of the phone.
//   - m: the request.
//
// It returns an error if the user is not registered, or if the phone
// does not answer with 2xx.
func (c *Channel) PhoneRequest(ctx context.Context, user string, m PhoneMessage) error {
	b, ok := c.reg.get(user)
	if !ok {
		return errNotRegistered
	}
	var contact sip.Uri
	if err := sip.ParseUri(b.Contact, &contact); err != nil {
		return fmt.Errorf("sip: contact of %s: %w", user, err)
	}
	ep := c.endpointNamed(b.Network)
	req := c.outRequest(sip.RequestMethod(m.Method), ep, user, b, contact)
	if m.Method == "NOTIFY" {
		req.AppendHeader(sip.NewHeader("Event", m.Event))
		req.AppendHeader(sip.NewHeader("Subscription-State", "active"))
	}
	if m.ContentType != "" {
		req.AppendHeader(sip.NewHeader("Content-Type", m.ContentType))
		req.SetBody(m.Body)
	}
	res, err := ep.client.Do(ctx, req)
	switch {
	case err != nil:
		return err
	case res == nil:
		return fmt.Errorf("sip: no response to %s", m.Method)
	case !res.IsSuccess():
		return fmt.Errorf("sip: %s %s: %d %s", m.Method, m.Event, res.StatusCode, res.Reason)
	}
	return nil
}

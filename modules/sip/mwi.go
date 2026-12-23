package sip

import (
	"context"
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

// mwiSub is one SUBSCRIBE dialog for message-summary (RFC 3842).
type mwiSub struct {
	user     string
	callID   string
	localTag string
	remote   sip.FromHeader // the From of the SUBSCRIBE: the To of each NOTIFY
	contact  sip.Uri        // the Contact of the phone: the request URI
	dest     string         // the address of the phone
	expires  time.Time
	cseq     uint32
}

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
	return "sip:" + user + "@" + c.client.Hostname()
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
		if s.user == user {
			subscribed = true
			s.cseq++
			go c.sendNotify(c.subNotify(s, s.cseq, "active;expires="+strconv.Itoa(int(time.Until(s.expires).Seconds())), body))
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
	req := sip.NewRequest(sip.NOTIFY, contact)
	from := &sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: user, Host: c.client.Hostname()}}
	from.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(from)
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: user, Host: contact.Host, Port: contact.Port}})
	c.mwiHeaders(req, "active", body)
	req.SetDestination(b.Source)
	go c.sendNotify(req)
}

// mwiHeaders adds the event headers and the body of a NOTIFY.
func (c *Channel) mwiHeaders(req *sip.Request, state string, body []byte) {
	req.AppendHeader(sip.NewHeader("Event", "message-summary"))
	req.AppendHeader(sip.NewHeader("Subscription-State", state))
	req.AppendHeader(sip.NewHeader("Content-Type", "application/simple-message-summary"))
	req.SetBody(body)
}

// subNotify builds a NOTIFY in the dialog of a subscription.
func (c *Channel) subNotify(s *mwiSub, cseq uint32, state string, body []byte) *sip.Request {
	req := sip.NewRequest(sip.NOTIFY, s.contact)
	from := &sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: s.user, Host: c.client.Hostname()}}
	from.Params.Add("tag", s.localTag)
	req.AppendHeader(from)
	to := s.remote
	req.AppendHeader(&sip.ToHeader{DisplayName: to.DisplayName, Address: to.Address, Params: to.Params.Clone()})
	callID := sip.CallIDHeader(s.callID)
	req.AppendHeader(&callID)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: sip.NOTIFY})
	req.AppendHeader(c.contact.Clone())
	c.mwiHeaders(req, state, body)
	req.SetDestination(s.dest)
	return req
}

// sendNotify sends a NOTIFY and logs a failure.
func (c *Channel) sendNotify(req *sip.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := c.client.Do(ctx, req)
	switch {
	case err != nil:
		c.log.Debug("sip: NOTIFY message-summary", "to", req.Recipient.String(), "err", err)
	case res != nil && !res.IsSuccess():
		c.log.Debug("sip: NOTIFY message-summary", "to", req.Recipient.String(), "status", res.StatusCode)
	}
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

// onSubscribe handles SUBSCRIBE for message-summary (RFC 3842, RFC
// 6665). The user must log in, and can subscribe only to its own box.
// Other event packages get 489.
func (c *Channel) onSubscribe(req *sip.Request, tx sip.ServerTransaction) {
	ip := sourceIP(req)
	if !c.admit(req, tx, ip) {
		return
	}
	ev := req.GetHeader("Event")
	if ev == nil || !strings.EqualFold(strings.TrimSpace(strings.Split(ev.Value(), ";")[0]), "message-summary") {
		c.respond(req, tx, 489, "Bad Event", sip.NewHeader("Allow-Events", "message-summary"))
		return
	}
	user, ok := c.authorize(req, tx, ip, false)
	if !ok {
		return
	}
	if to := req.To(); to == nil || (to.Address.User != user && to.Address.User != "") {
		c.respond(req, tx, 403, "Forbidden")
		return
	}
	expires := mwiMaxExpires
	if h := req.GetHeader("Expires"); h != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(h.Value())); err == nil && v >= 0 {
			expires = min(v, mwiMaxExpires)
		}
	}
	contact := req.Contact()
	from := req.From()
	if contact == nil || from == nil {
		c.respond(req, tx, 400, "Bad Request")
		return
	}

	id := req.CallID().Value()
	c.mwi.mu.Lock()
	if c.mwi.subs == nil {
		c.mwi.subs = make(map[string]*mwiSub)
	}
	s, ok := c.mwi.subs[id]
	if !ok {
		s = &mwiSub{user: user, callID: id, localTag: sip.GenerateTagN(16), remote: sip.FromHeader{DisplayName: from.DisplayName, Address: from.Address, Params: from.Params.Clone()}}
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

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	if to := res.To(); to != nil {
		if _, has := to.Params.Get("tag"); !has {
			to.Params.Add("tag", s.localTag)
		}
	}
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	res.AppendHeader(c.contact.Clone())
	if err := tx.Respond(res); err != nil {
		c.log.Debug("sip: respond to SUBSCRIBE", "err", err)
		return
	}

	// The first NOTIFY gives the state at once (RFC 6665 section 4.2.1.2).
	n, o := 0, 0
	if cn := c.counts.Load(); cn != nil {
		n, o, _ = (*cn).MessageCounts(user)
	}
	state := "active;expires=" + strconv.Itoa(expires)
	if expires == 0 {
		state = "terminated;reason=timeout"
	}
	go c.sendNotify(c.subNotify(s, cseq, state, summary(c.account(user), n, o)))
	c.log.Info("sip: subscribe message-summary", "user", user, "expires", expires)
}

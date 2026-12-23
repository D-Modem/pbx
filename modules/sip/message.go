package sip

import (
	"context"
	"time"

	"github.com/emiago/sipgo/sip"
)

// maxMessage is the largest body of a MESSAGE. RFC 3428 section 8
// keeps a MESSAGE below the path MTU when it goes over UDP. The SIP
// library sends at most 1300 bytes over UDP, and the relayed request
// needs about 400 bytes of headers.
const maxMessage = 900

// onMessage relays an instant message (RFC 3428) from a local user to
// the registered phone of another local user of the same tenant. The
// sender must log in. The answer of the receiving phone goes back to
// the sender. D-PBX does not keep a message for a phone that is not
// registered: the sender gets 480.
func (c *Channel) onMessage(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	ip := sourceIP(req)
	if !c.admit(req, tx, ip) {
		return
	}
	if ep.noRegister {
		c.respond(req, tx, 403, "Forbidden") // no phones on this network
		return
	}
	if len(req.Body()) > maxMessage {
		c.respond(req, tx, 413, "Request Entity Too Large")
		return
	}
	user, ok := c.authorize(req, tx, ip, true)
	if !ok {
		return
	}
	to := qualify(req.Recipient.User, tenantOfUser(user))
	if _, known := (*c.users.Load())[to]; !known {
		c.respond(req, tx, 404, "Not Found")
		return
	}
	b, ok := c.reg.get(to)
	if !ok {
		c.respond(req, tx, 480, "Temporarily Unavailable")
		return
	}
	var contact sip.Uri
	if err := sip.ParseUri(b.Contact, &contact); err != nil {
		c.respond(req, tx, 480, "Temporarily Unavailable")
		return
	}
	out := c.endpointNamed(b.Network)
	fwd := sip.NewRequest(sip.MESSAGE, contact)
	from := &sip.FromHeader{Address: c.accountURI(out, user)}
	if f := req.From(); f != nil {
		from.DisplayName = f.DisplayName
	}
	from.Params.Add("tag", sip.GenerateTagN(16))
	fwd.AppendHeader(from)
	fwd.AppendHeader(&sip.ToHeader{Address: c.accountURI(out, to)})
	if ct := req.GetHeader("Content-Type"); ct != nil {
		fwd.AppendHeader(sip.NewHeader("Content-Type", ct.Value()))
	}
	fwd.SetBody(req.Body())
	fwd.SetDestination(b.Source)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := out.client.Do(ctx, fwd)
	if err != nil || res == nil {
		c.respond(req, tx, 408, "Request Timeout")
		return
	}
	c.respond(req, tx, res.StatusCode, res.Reason)
	c.log.Info("sip: message", "from", user, "to", to, "status", res.StatusCode)
}

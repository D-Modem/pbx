package sip

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/emiago/sipgo/sip"
)

// maxMessage is the largest body of a MESSAGE. RFC 3428 section 8
// keeps a MESSAGE below the path MTU when it goes over UDP. The SIP
// library sends at most 1300 bytes over UDP, and the relayed request
// needs about 400 bytes of headers.
const maxMessage = 900

// textTimeout is the time to send a message to a phone or a trunk.
const textTimeout = 30 * time.Second

// onMessage takes an instant message (RFC 3428) from a local user. A
// message to another local user of the same tenant goes to the
// registered phone of that user; the answer of the phone goes back to
// the sender. With TextTrunk, a message to a number goes out as an SMS
// or a USSD request. The sender must log in. D-PBX does not keep a
// message for a phone that is not registered: the sender gets 480.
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
	var name, ctype string
	if f := req.From(); f != nil {
		name = f.DisplayName
	}
	if ct := req.GetHeader("Content-Type"); ct != nil {
		ctype = ct.Value()
	}
	to := qualify(req.Recipient.User, tenantOfUser(user))
	ctx, cancel := context.WithTimeout(context.Background(), textTimeout)
	defer cancel()
	if members, ok := c.cfg.ChatRooms[to]; ok {
		code, reason := c.toRoom(ctx, user, name, to, ctype, members, req.Body())
		c.respond(req, tx, code, reason)
		return
	}
	if _, known := (*c.users.Load())[to]; !known {
		if c.inboxes != nil && c.inboxes.TakeText(req.Recipient.User, module.Text{
			From: user, Name: name, To: req.Recipient.User, Body: string(req.Body()), ReplyTo: "sip:" + user,
		}) {
			c.respond(req, tx, 200, "OK") // an app, for example the TTY relay, takes it
			c.log.Info("sip: message to an app", "from", user, "to", req.Recipient.User)
			return
		}
		c.toTrunk(ctx, req, tx, user, name, ctype)
		return
	}
	code, reason := c.relayOrHold(ctx, user, name, to, ctype, req.Body())
	c.respond(req, tx, code, reason)
	c.log.Info("sip: message", "from", user, "to", to, "status", code)
}

// relayOrHold sends a message to a local user, as relay does. If no
// phone of the user is registered, the message waits in the message
// store, and the status is 202.
func (c *Channel) relayOrHold(ctx context.Context, from, name, to, ctype string, body []byte) (int, string) {
	code, reason := c.relay(ctx, from, name, to, ctype, body)
	if code == 480 && c.holdText(heldText{From: from, Name: name, To: to, Type: ctype, Body: string(body)}) {
		return 202, "Accepted"
	}
	return code, reason
}

// toRoom sends a message to each other member of a chat room. The
// members get it from the room, with the sender in front of the text,
// so that an answer goes to the room. Only a member can send. The chat
// bridge (SetChatHook) also gets the message.
//
//   - user: the sender.
//   - room: the room, as Config.ChatRooms names it.
//   - members: the members of the room.
func (c *Channel) toRoom(ctx context.Context, user, name, room, ctype string, members []string, body []byte) (int, string) {
	if !slices.Contains(members, user) {
		return 403, "Forbidden"
	}
	if mt, _, _ := strings.Cut(ctype, ";"); ctype != "" && !strings.EqualFold(strings.TrimSpace(mt), "text/plain") {
		return 415, "Unsupported Media Type" // the name of the sender goes in front of the text
	}
	who := cmp.Or(name, user)
	text := who + ": " + string(body)
	if len(text) > maxMessage {
		return 413, "Request Entity Too Large"
	}
	sent := c.sendRoom(ctx, room, user, members, text)
	if h := c.chatHook.Load(); h != nil {
		h.RoomText(room, user, name, string(body))
	}
	c.log.Info("sip: message to a room", "from", user, "room", room, "members", len(members)-1, "sent", sent)
	return 200, "OK"
}

// sendRoom sends a text from a room to its members, and returns the
// number of members that got it or that wait for it.
//
//   - skip: the member that does not get the text (the sender); empty
//     for none.
//   - text: the text, with the sender in front.
func (c *Channel) sendRoom(ctx context.Context, room, skip string, members []string, text string) int {
	sent := 0
	for _, m := range members {
		if m == skip {
			continue
		}
		if code, _ := c.relayOrHold(ctx, room, room, m, "", []byte(text)); code/100 == 2 {
			sent++
		}
	}
	return sent
}

// PostToRoom sends a message from outside D-PBX, for example from a
// Matrix room, to each member of a chat room. The chat bridge does not
// get it back.
//
//   - room: the room, as Config.ChatRooms names it.
//   - who: the name of the sender, which goes in front of the text.
//   - text: the message.
func (c *Channel) PostToRoom(ctx context.Context, room, who, text string) error {
	members, ok := c.cfg.ChatRooms[room]
	if !ok {
		return fmt.Errorf("%w: no chat room %q", module.ErrNoText, room)
	}
	text = who + ": " + text
	if len(text) > maxMessage {
		return fmt.Errorf("sip: the message has %d bytes; the limit is %d", len(text), maxMessage)
	}
	ctx, cancel := context.WithTimeout(ctx, textTimeout)
	defer cancel()
	sent := c.sendRoom(ctx, room, "", members, text)
	c.log.Info("sip: message to a room from a bridge", "from", who, "room", room, "sent", sent)
	return nil
}

// toTrunk sends a message to a number with TextTrunk.
func (c *Channel) toTrunk(ctx context.Context, req *sip.Request, tx sip.ServerTransaction, user, name, ctype string) {
	// A USSD code has "#", which a SIP URI has as "%23".
	num, err := url.PathUnescape(req.Recipient.User)
	if err != nil || c.cfg.TextTrunk == "" || c.texts == nil || num == "" || strings.Trim(num, "+0123456789*#") != "" {
		c.respond(req, tx, 404, "Not Found")
		return
	}
	if mt, _, _ := strings.Cut(ctype, ";"); ctype != "" && !strings.EqualFold(strings.TrimSpace(mt), "text/plain") {
		c.respond(req, tx, 415, "Unsupported Media Type") // an SMS has only text
		return
	}
	trunk, modem, _ := strings.Cut(c.cfg.TextTrunk, "@")
	target := trunk + ":" + num
	if modem != "" {
		target += "@" + modem
	}
	err = c.texts.SendText(ctx, target, module.Text{
		From: user, Name: name, To: num, Body: string(req.Body()), ReplyTo: "sip:" + user,
	})
	code, reason := 200, "OK"
	switch {
	case errors.Is(err, module.ErrNoText):
		code, reason = 404, "Not Found"
	case errors.Is(err, module.ErrTextForbidden):
		code, reason = 403, "Forbidden"
	case err != nil:
		code, reason = 503, "Service Unavailable"
	}
	c.respond(req, tx, code, reason)
	c.log.Info("sip: message to a trunk", "from", user, "target", target, "status", code, "err", err)
}

// relay sends a MESSAGE to the registered phone of a local user, and
// returns the status of the answer.
//
//   - from, name: the user or number of the sender, and its display
//     name.
//   - to: the local user.
//   - ctype: the Content-Type; empty for text/plain.
func (c *Channel) relay(ctx context.Context, from, name, to, ctype string, body []byte) (int, string) {
	b, ok := c.binding(to)
	if !ok {
		return 480, "Temporarily Unavailable"
	}
	var contact sip.Uri
	if err := sip.ParseUri(b.Contact, &contact); err != nil {
		return 480, "Temporarily Unavailable"
	}
	out := c.endpointNamed(b.Network)
	fwd := sip.NewRequest(sip.MESSAGE, contact)
	sender := from // a number gets the domain of the tenant of the receiver
	if tenantOfUser(from) == "" {
		sender = qualify(from, tenantOfUser(to))
	}
	fh := &sip.FromHeader{Address: c.accountURI(out, sender), DisplayName: name}
	fh.Address.User = strings.ReplaceAll(fh.Address.User, "#", "%23") // a USSD code
	fh.Params.Add("tag", sip.GenerateTagN(16))
	fwd.AppendHeader(fh)
	fwd.AppendHeader(&sip.ToHeader{Address: c.accountURI(out, to)})
	if ctype == "" {
		ctype = "text/plain;charset=UTF-8"
	}
	fwd.AppendHeader(sip.NewHeader("Content-Type", ctype))
	fwd.SetBody(body)
	fwd.SetDestination(b.Source)
	res, err := out.client.Do(ctx, fwd)
	if err != nil || res == nil {
		return 408, "Request Timeout"
	}
	return res.StatusCode, res.Reason
}

// SendText sends a text message to the phone of a local user
// (module.Texter), for example an SMS from a USB modem.
//
//   - target: "sip:201", or "sip:201@acme" for a user of a tenant.
//   - t: the message. t.From is the number of the sender.
func (c *Channel) SendText(ctx context.Context, target string, t module.Text) error {
	user, ok := c.LocalUser(target)
	if !ok {
		return fmt.Errorf("%w: %q is not a local user", module.ErrNoText, target)
	}
	if _, known := (*c.users.Load())[user]; !known {
		return fmt.Errorf("sip: no user %q", user)
	}
	if len(t.Body) > maxMessage {
		return fmt.Errorf("sip: the message has %d bytes; the limit is %d", len(t.Body), maxMessage)
	}
	ctx, cancel := context.WithTimeout(ctx, textTimeout)
	defer cancel()
	code, reason := c.relayOrHold(ctx, t.From, t.Name, user, "", []byte(t.Body))
	c.log.Info("sip: message", "from", t.From, "to", user, "status", code)
	if code/100 != 2 {
		return fmt.Errorf("sip: the phone of %s answered %d %s", user, code, reason)
	}
	return nil
}

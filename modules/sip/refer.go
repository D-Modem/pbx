package sip

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// referable is the transfer part of an incoming call or an outgoing
// leg (module.Transferable). Only a phone of a user that logged in can
// transfer: a REFER from a trunk is refused.
type referable struct {
	xfers   chan module.Transfer
	by      guard.Caller // the user of the phone
	allowed bool
	// send sends a request in the dialog; it is set when the call is
	// answered.
	send    func(ctx context.Context, req *sip.Request) (*sip.Response, error)
	contact sip.Uri // the Contact of the phone
	dest    string  // the address of the phone, host:port
}

// newReferable makes the transfer part of a call or leg.
//
//   - by: the user of the phone.
//   - allowed: the phone can transfer.
func newReferable(by guard.Caller, allowed bool) *referable {
	return &referable{xfers: make(chan module.Transfer, 1), by: by, allowed: allowed}
}

// notify tells the phone the result of its transfer: a NOTIFY with
// the final status in a message/sipfrag body (RFC 3515 section 2.4.5).
// The implicit subscription ends with it.
func (r *referable) notify(ok bool, log func(msg string, args ...any)) {
	if r.send == nil {
		return
	}
	frag := "SIP/2.0 200 OK\r\n"
	if !ok {
		frag = "SIP/2.0 503 Service Unavailable\r\n"
	}
	req := sip.NewRequest(sip.NOTIFY, r.contact)
	req.AppendHeader(sip.NewHeader("Event", "refer"))
	req.AppendHeader(sip.NewHeader("Subscription-State", "terminated;reason=noresource"))
	req.AppendHeader(sip.NewHeader("Content-Type", "message/sipfrag;version=2.0"))
	req.SetBody([]byte(frag))
	if r.dest != "" {
		req.SetDestination(r.dest) // the phone can be behind NAT
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := r.send(ctx, req); err != nil {
		log("sip: NOTIFY of a transfer", "err", err)
	}
}

// errReferTo tells that a Refer-To header is not valid.
var errReferTo = errors.New("sip: the Refer-To header is not valid")

// parseReferTo reads the Refer-To header of a REFER. A blind transfer
// gives the user of the URI as the target. An attended transfer has a
// Replaces header in the URI (RFC 3891); it gives the Call-ID of the
// dialog to replace.
//
//   - v: the header value, for example "<sip:300@pbx>" or
//     "<sip:301@pbx?Replaces=abc%40phone%3Bto-tag%3D1%3Bfrom-tag%3D2>".
func parseReferTo(v string) (target, replaces string, err error) {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, '<'); i >= 0 {
		j := strings.IndexByte(v[i:], '>')
		if j < 0 {
			return "", "", errReferTo
		}
		v = v[i+1 : i+j]
	}
	uri, headers, _ := strings.Cut(v, "?")
	if headers != "" {
		q, err := url.ParseQuery(headers)
		if err != nil {
			return "", "", errReferTo
		}
		for k, vals := range q {
			if strings.EqualFold(k, "Replaces") && len(vals) > 0 {
				callID, _, _ := strings.Cut(vals[0], ";")
				if callID == "" {
					return "", "", errReferTo
				}
				return "", callID, nil
			}
		}
	}
	if len(uri) < 4 || !strings.EqualFold(uri[:4], "sip:") {
		return "", "", errReferTo
	}
	user, _, hasHost := strings.Cut(uri[4:], "@")
	user, _, _ = strings.Cut(user, ";")
	if !hasHost || user == "" {
		return "", "", errReferTo
	}
	if u, err := url.PathUnescape(user); err == nil {
		user = u
	}
	return user, "", nil
}

// onRefer handles a REFER in an answered dialog: a phone transfers its
// call (RFC 3515). The bridge of the call does the transfer and tells
// the result with Transfer.Done.
func (c *Channel) onRefer(_ *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	if !c.admit(req, tx, sourceIP(req)) {
		return
	}
	s, ok := c.findStream(req)
	if !ok {
		c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
		return
	}
	if sourceAddr(req.Source()) != s.peer || s.ref == nil || !s.ref.allowed {
		c.respond(req, tx, 403, "Forbidden")
		return
	}
	h := req.GetHeader("Refer-To")
	if h == nil {
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	target, replaces, err := parseReferTo(h.Value())
	if err != nil {
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	c.respond(req, tx, 202, "Accepted")
	ref := s.ref
	t := module.Transfer{Target: target, Replaces: replaces, Done: func(ok bool) { go ref.notify(ok, c.log.Debug) }}
	select {
	case ref.xfers <- t:
		c.log.Info("sip: transfer", "id", req.CallID().Value(), "by", ref.by.User, "target", target, "replaces", replaces)
	default:
		go ref.notify(false, c.log.Debug) // a transfer of this call waits already
	}
}

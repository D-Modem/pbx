package main

import (
	"context"
	"net"
	"net/netip"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/service/phonectl"
)

// sipPhones gives the controller of the desk phones the SIP channel.
type sipPhones struct{ ch *sip.Channel }

// Request sends a request with no dialog to the phone of a user.
func (p sipPhones) Request(ctx context.Context, user, method, event, ctype string, body []byte) error {
	return p.ch.PhoneRequest(ctx, user, sip.PhoneMessage{Method: method, Event: event, ContentType: ctype, Body: body})
}

// Text sends a SIP MESSAGE from the PBX to the phone of a user.
func (p sipPhones) Text(ctx context.Context, user, text string) error {
	return p.ch.SendText(ctx, "sip:"+user, module.Text{From: "PBX", Body: text})
}

// Addr returns the IP address that the phone of a user registered from.
func (p sipPhones) Addr(user string) (string, bool) {
	b, ok := p.ch.Registered(user)
	if !ok {
		return "", false
	}
	ap, err := netip.ParseAddrPort(b.Source)
	if err != nil {
		host, _, err := net.SplitHostPort(b.Source)
		return host, err == nil && host != ""
	}
	return ap.Addr().String(), true
}

// newPhoneControl returns the controller of the desk phones of the
// "phone_control" object; nil for no object or no SIP channel.
//
//   - m: the SIP channel.
func newPhoneControl(cfg *phonectl.Config, m module.Module) *phonectl.Controller {
	ch, ok := m.(*sip.Channel)
	if cfg == nil || !ok {
		return nil
	}
	return phonectl.New(*cfg, sipPhones{ch})
}

package sip

import (
	"net/textproto"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/location"
)

// geoBoundary is the boundary of the body of an INVITE with a location.
const geoBoundary = "dpbx-geo-boundary"

// geolocate puts the location of an emergency call into an INVITE to
// a trunk (RFC 6442): a Geolocation header that points to a PIDF-LO
// part of a multipart body, and Geolocation-Routing, so that the
// carrier can route the call with the location.
//
//   - offer: the SDP of the INVITE.
//   - user: the caller ID, for the entity of the document.
//   - host: the host of D-PBX.
//
// It returns the body and its Content-Type.
func geolocate(req *sip.Request, offer []byte, loc *location.Location, user, host string) ([]byte, string) {
	id := sip.GenerateTagN(16) + "@" + host
	doc := loc.PIDF("pres:"+user+"@"+host, time.Now())
	req.AppendHeader(sip.NewHeader("Geolocation", "<cid:"+id+">"))
	req.AppendHeader(sip.NewHeader("Geolocation-Routing", "yes"))
	return multipartBody(geoBoundary,
		mimePart{textproto.MIMEHeader{"Content-Type": {"application/sdp"}}, offer},
		mimePart{textproto.MIMEHeader{"Content-Type": {pidfType}, "Content-ID": {"<" + id + ">"}}, doc})
}

// maxUDP is the largest request that the SIP library sends over UDP.
const maxUDP = 1300

// withLocation returns the body of an emergency INVITE to a trunk with
// the location of the caller. When the INVITE is too large for UDP, it
// returns the SDP alone: the call must go, also with no location.
func (c *Channel) withLocation(req *sip.Request, t *trunk, offer []byte, opts module.DialOptions) ([]byte, string) {
	body, ctype := geolocate(req, offer, opts.Caller.Location, fromOrAnonymous(opts.From), req.From().Address.Host)
	// Content-Type and Content-Length come after; give them 100 bytes.
	if t.cfg.Transport != "udp" || len(req.String())+len(body)+100 <= maxUDP {
		return body, ctype
	}
	req.RemoveHeader("Geolocation")
	req.RemoveHeader("Geolocation-Routing")
	c.log.Warn("sip: the location of the emergency call does not fit in UDP; set the transport of the trunk to tcp or tls", "trunk", t.name)
	return offer, "application/sdp"
}

// phoneLocation returns the location that a phone sent by value in a
// multipart INVITE (RFC 6442); nil if none. D-PBX does not fetch a
// location by reference (an HTTP URI).
//
//   - boundary: the boundary of the body; "" if the body is not
//     multipart.
func phoneLocation(req *sip.Request, boundary string) *location.Location {
	h := req.GetHeader("Geolocation")
	if h == nil || boundary == "" || !strings.Contains(h.Value(), "cid:") {
		return nil
	}
	doc := bodyPart(req.Body(), boundary, pidfType)
	if doc == nil {
		return nil
	}
	loc, err := location.Parse(doc, true)
	if err != nil {
		return nil
	}
	loc.Source = "phone"
	return loc
}

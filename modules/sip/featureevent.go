package sip

import (
	"context"
	"encoding/xml"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
)

// The feature key synchronization of BroadSoft (as-feature-event): the
// DND and forward keys of a phone show the settings of D-PBX, and a
// press of a key changes the settings. Poly, Yealink and Cisco phones
// support it.
const (
	evFeature   = "as-feature-event"
	featureType = "application/x-as-feature-event+xml"
	featureNS   = "http://www.ecma-international.org/standards/ecma-323/csta/ed3"
)

// The forward types of the feature events, and the setting of each.
var forwardTypes = []struct {
	name string
	get  func(*module.UserFeatures) *string
}{
	{"forwardImmediate", func(f *module.UserFeatures) *string { return &f.ForwardAll }},
	{"forwardBusy", func(f *module.UserFeatures) *string { return &f.ForwardBusy }},
	{"forwardNoAns", func(f *module.UserFeatures) *string { return &f.ForwardNoAnswer }},
}

// featureRequest is a SetDoNotDisturb or a SetForwarding request in the
// body of a SUBSCRIBE.
type featureRequest struct {
	XMLName  xml.Name
	DND      string `xml:"doNotDisturbOn"`
	Type     string `xml:"forwardingType"`
	Activate string `xml:"activateForward"`
	To       string `xml:"forwardDN"`
}

// featureBodies returns the bodies of the NOTIFY requests that give the
// DND and forward settings of a user: one for DND, then one for each
// forward type. A phone reads each one alone.
func featureBodies(user string, f module.UserFeatures) [][]byte {
	dev := "<device>" + html.EscapeString(user) + "</device>"
	head := `<?xml version="1.0" encoding="UTF-8"?>` + "\n"
	out := [][]byte{[]byte(head + `<DoNotDisturbEvent xmlns="` + featureNS + `">` + dev +
		"<doNotDisturbOn>" + strconv.FormatBool(f.DND) + "</doNotDisturbOn></DoNotDisturbEvent>")}
	for _, t := range forwardTypes {
		to := *t.get(&f)
		out = append(out, []byte(head+`<ForwardingEvent xmlns="`+featureNS+`">`+dev+
			"<forwardingType>"+t.name+"</forwardingType><forwardStatus>"+strconv.FormatBool(to != "")+
			"</forwardStatus><forwardTo>"+html.EscapeString(to)+"</forwardTo></ForwardingEvent>"))
	}
	return out
}

// validForwardDN tells if a forward number from a phone is a dial
// string: digits, "+", "*" and "#", at most 32 characters.
func validForwardDN(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	return strings.Trim(s, "0123456789+*#") == ""
}

// applyFeature changes the settings of a user with a request of a
// phone. It returns false if the body is not a request that D-PBX
// knows; the settings then stay.
//
//   - body: the body of the SUBSCRIBE.
func (c *Channel) applyFeature(ctx context.Context, user string, body []byte) bool {
	var r featureRequest
	if xml.Unmarshal(body, &r) != nil {
		return false
	}
	f, err := c.features.UserFeatures(ctx, user)
	if err != nil {
		return false
	}
	switch r.XMLName.Local {
	case "SetDoNotDisturb":
		f.DND = strings.TrimSpace(r.DND) == "true"
	case "SetForwarding":
		var p *string
		for _, t := range forwardTypes {
			if t.name == strings.TrimSpace(r.Type) {
				p = t.get(&f)
			}
		}
		to := strings.TrimSpace(r.To)
		switch {
		case p == nil:
			return false
		case strings.TrimSpace(r.Activate) != "true":
			*p = ""
		case validForwardDN(to):
			*p = to
		case to != "" || *p == "":
			return false // a bad number, or on with no number
		}
	default:
		return false
	}
	if err := c.features.SetUserFeatures(ctx, user, f); err != nil {
		c.log.Info("sip: feature key", "user", user, "err", err)
		return false
	}
	c.log.Info("sip: feature key", "user", user, "request", r.XMLName.Local)
	return true
}

// featureState returns the NOTIFY bodies of the settings of a user, or
// nil if the settings are not available.
func (c *Channel) featureState(user string) [][]byte {
	if c.features == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	f, err := c.features.UserFeatures(ctx, user)
	if err != nil {
		return nil
	}
	return featureBodies(user, f)
}

// FeaturesChanged sends the new DND and forward settings of a user to
// the phones that subscribed to as-feature-event. The features service
// calls it after each change (features.Watched), so a change in the
// web GUI, the user portal or a feature code shows on the keys.
//
//   - user: the user whose settings changed.
//   - f: the new settings.
func (c *Channel) FeaturesChanged(user string, f module.UserFeatures) {
	bodies := featureBodies(user, f)
	c.mwi.mu.Lock()
	defer c.mwi.mu.Unlock()
	now := time.Now()
	for _, s := range c.mwi.subs {
		if s.event != evFeature || s.user != user || now.After(s.expires) {
			continue
		}
		state := "active;expires=" + strconv.Itoa(int(time.Until(s.expires).Seconds()))
		for _, b := range bodies {
			s.cseq++
			c.queueNotify(s, c.subNotify(s, s.cseq, state, b))
		}
	}
}

// queueFeatureState queues the NOTIFY requests after the first one of a
// new as-feature-event subscription: the forward settings.
//
//   - rest: the bodies after the first one.
func (c *Channel) queueFeatureState(s *mwiSub, state string, rest [][]byte) {
	c.mwi.mu.Lock()
	defer c.mwi.mu.Unlock()
	for _, b := range rest {
		s.cseq++
		c.queueNotify(s, c.subNotify(s, s.cseq, state, b))
	}
}

// init adds the body type of as-feature-event to the NOTIFY types.
func init() { contentTypes[evFeature] = featureType }

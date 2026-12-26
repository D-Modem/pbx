package guard

import (
	"errors"
	"net/netip"
	"strings"

	"github.com/D-Modem/pbx/service/location"
)

// Policy decides who can make an outbound call to which number.
//
// The zero Policy is strict: an outbound call needs an authenticated
// caller, and DefaultDeny and DefaultAllow decide the numbers.
//
// The longest matching prefix decides: a number is refused if its
// longest Deny prefix is longer than its longest Allow prefix. Thus,
// Allow "+1" with Deny "+" permits North America, and Deny "+1900"
// refuses premium numbers in it.
type Policy struct {
	// AllowAnonymous permits outbound calls from callers that did not
	// authenticate. Keep it false on a server that the internet can
	// reach.
	AllowAnonymous bool
	// Deny and Allow are number prefixes, compared after Check
	// normalizes the number. Nil uses DefaultDeny and DefaultAllow.
	Deny, Allow []string
}

// DefaultAllow permits North American numbers in E.164 form.
var DefaultAllow = []string{"+1"}

// DefaultDeny refuses the destinations that toll fraud uses most, for
// a server in North America: international calls, premium numbers, and
// the Caribbean area codes of the North American Numbering Plan, which
// cost as much as international calls. Change it for other countries.
var DefaultDeny = func() []string {
	out := []string{"+", "011", "900", "976"}
	costly := []string{
		"900", "976", // premium rate
		"242", "246", "264", "268", "284", "345", "441", "473", "649", "658", "664",
		"721", "758", "767", "784", "809", "829", "849", "868", "869", "876",
	}
	for _, c := range costly {
		out = append(out, "+1"+c, "1"+c)
	}
	return out
}()

// Errors that Check returns. The SIP layer answers 403 Forbidden.
var (
	ErrAnonymous   = errors.New("guard: an outbound call needs an authenticated caller")
	ErrDestination = errors.New("guard: calls to this number are not permitted")
)

// The reasons of a forwarded call (Caller.DivertReason).
const (
	DivertUnconditional = "unconditional"
	DivertBusy          = "busy"
	DivertNoAnswer      = "no-answer"
)

// Caller is who makes a call.
type Caller struct {
	Authenticated bool   // the caller passed SIP digest authentication
	User          string // the SIP user name, for the logs
	Name          string // the caller ID name (the SIP display name); empty if none
	// Diverted is the user or number that forwarded the call, for
	// example a phone of another PBX that sends its calls to the
	// voicemail of D-PBX; empty if the call was not forwarded.
	Diverted string
	// DivertReason tells why: DivertUnconditional, DivertBusy,
	// DivertNoAnswer, or "" if not known.
	DivertReason string
	Trunk        string // the trunk that the call came in on; empty if none
	Context      string // the dialplan context of the call; empty for the default (core.Dialplan)
	Tenant       string // the tenant of the user; empty for none
	// Attest is the STIR/SHAKEN result that the trunk gives for the
	// caller ID: "A", "B" or "C" (passed, at that level), "failed",
	// "none" (not signed), or "" (the trunk tells nothing).
	Attest string
	// Origin tells where the caller is, for emergency calls: OriginPremises
	// (a phone on the site), OriginOutside, or "" (the channel does not
	// know; core decides from Trunk and Authenticated).
	Origin string
	// Desk is the device account of a hot desk (app.hotdesk) when a user
	// is logged in at it: User is then the logged-in user. Empty if
	// none.
	Desk string
	// Addr is the IP address of the device of the caller; zero if the
	// channel does not know it.
	Addr netip.Addr
	// Location is the location that the phone sent in the call
	// (PIDF-LO). On an emergency call to the trunk, it is the location
	// that D-PBX sends to the carrier. nil if none.
	Location *location.Location
}

// ContextEmergency is the context of an emergency call from the site.
const ContextEmergency = "emergency"

// The values of Caller.Origin.
const (
	OriginPremises = "premises" // a phone or line on the site, for example a courtesy line
	OriginOutside  = "outside"  // a trunk, a dial-in modem, or a SIP caller from another network
)

// Check tells if a caller can call a number.
//
//   - c: the caller.
//   - number: the dialled number. Check removes spaces, dashes, dots
//     and parentheses before it compares the prefixes.
func (p *Policy) Check(c Caller, number string) error {
	if !c.Authenticated && !p.AllowAnonymous {
		return ErrAnonymous
	}
	n := normalize(number)
	deny, allow := p.Deny, p.Allow
	if deny == nil {
		deny = DefaultDeny
	}
	if allow == nil {
		allow = DefaultAllow
	}
	if longest(n, deny) > longest(n, allow) {
		return ErrDestination
	}
	return nil
}

// longest returns the length of the longest prefix in list that n
// starts with, or 0.
func longest(n string, list []string) int {
	best := 0
	for _, p := range list {
		if len(p) > best && strings.HasPrefix(n, p) {
			best = len(p)
		}
	}
	return best
}

// normalize removes the characters that people put in numbers for
// reading.
func normalize(number string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '.', '(', ')':
			return -1
		}
		return r
	}, number)
}

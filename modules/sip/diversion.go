package sip

import (
	"strings"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/service/guard"
)

// sipReasons are the diversion reasons of RFC 5806 that D-PBX knows.
var sipReasons = map[string]string{
	"unconditional": guard.DivertUnconditional,
	"user-busy":     guard.DivertBusy,
	"no-answer":     guard.DivertNoAnswer,
}

// diversion reads the newest Diversion header of an INVITE (RFC 5806):
// the user that forwarded the call and the reason. It returns "" for a
// call with no Diversion header. Only a trusted trunk sets it.
func diversion(req *sip.Request) (user, reason string) {
	h := req.GetHeader("Diversion")
	if h == nil {
		return "", ""
	}
	// The newest diversion is the first entry.
	first := splitHeader(h.Value())
	if len(first) == 0 {
		return "", ""
	}
	e := first[0]
	i := strings.IndexByte(e, '<') // after the display name, if any
	if i < 0 {
		return "", ""
	}
	uri, params, ok := cutAngle(e[i:])
	if !ok {
		return "", ""
	}
	reason = sipReasons[strings.ToLower(paramOf(params, "reason"))]
	if num, ok := strings.CutPrefix(uri, "tel:"); ok {
		num, _, _ = strings.Cut(num, ";")
		return num, reason
	}
	var u sip.Uri
	if err := sip.ParseUri(uri, &u); err != nil {
		return "", ""
	}
	return u.User, reason
}

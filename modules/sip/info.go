package sip

import (
	"strconv"
	"strings"

	"github.com/emiago/sipgo/sip"
)

// onInfo takes a key from a SIP INFO request in a call: the DTMF of
// phones and gateways that do not send RFC 4733 events. The key goes
// into the media of the call as a telephone event, so that the apps
// and a bridged leg see it as an RTP event. The bodies are
// application/dtmf-relay ("Signal=5" and "Duration=160" lines) and
// application/dtmf (the key only). Other INFO bodies get 415.
func (c *Channel) onInfo(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	s, ok := c.findStream(req)
	if !ok {
		c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
		return
	}
	// Only the far end of the call, or a trunk, can send keys.
	if src := sourceAddr(req.Source()); src != s.peer {
		if _, trusted := c.source(req.Source()); !trusted {
			c.respond(req, tx, 403, "Forbidden")
			return
		}
	}
	var ctype string
	if h := req.GetHeader("Content-Type"); h != nil {
		ctype = strings.ToLower(strings.TrimSpace(strings.Split(h.Value(), ";")[0]))
	}
	var key byte
	switch ctype {
	case "application/dtmf-relay":
		key = relayKey(string(req.Body()))
	case "application/dtmf":
		key = signalKey(strings.TrimSpace(string(req.Body())))
	case "":
		c.respond(req, tx, 200, "OK") // an empty INFO: a keep-alive
		return
	default:
		c.respond(req, tx, 415, "Unsupported Media Type", sip.NewHeader("Accept", "application/dtmf-relay, application/dtmf"))
		return
	}
	if key == 0 || !s.rtp.InjectEvent(key) {
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	c.respond(req, tx, 200, "OK")
}

// relayKey returns the key of an application/dtmf-relay body, or 0.
func relayKey(body string) byte {
	for line := range strings.Lines(body) {
		name, value, ok := strings.Cut(line, "=")
		if ok && strings.EqualFold(strings.TrimSpace(name), "Signal") {
			return signalKey(strings.TrimSpace(value))
		}
	}
	return 0
}

// signalKey returns the key of a Signal value: a key character, or
// the event code 0-15 (10 is "*" and 11 is "#").
func signalKey(v string) byte {
	if len(v) == 1 {
		k := v[0]
		if k >= 'a' && k <= 'd' {
			k -= 'a' - 'A'
		}
		if k >= '0' && k <= '9' || k == '*' || k == '#' || k >= 'A' && k <= 'D' {
			return k
		}
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 10 || n > 15 {
		return 0
	}
	return "*#ABCD"[n-10]
}

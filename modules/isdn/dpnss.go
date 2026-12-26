package isdn

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/dpnss"
	"github.com/D-Modem/pbx/service/guard"
)

// The diversion reasons of guard.Caller and of DPNSS.
var dpnssReasons = map[string]dpnss.Divert{
	guard.DivertUnconditional: dpnss.DivertImmediate,
	guard.DivertBusy:          dpnss.DivertBusy,
	guard.DivertNoAnswer:      dpnss.DivertNoReply,
}

// maxDiversions is the most diversions that the other PBX can ask for
// on one outgoing call.
const maxDiversions = 3

// incomingDPNSS routes an incoming DPNSS call.
func (c *Channel) incomingDPNSS(s *span, call *dpnss.Call) {
	in := c.newIncoming(s, call, call.Channel, false)
	if in == nil {
		return
	}
	st := call.Setup
	in.caller.User, in.caller.Name, in.caller.Diverted = st.Calling, st.Name, st.Diverted
	for r, d := range dpnssReasons {
		if d == st.Divert && st.Diverted != "" {
			in.caller.DivertReason = r
		}
	}
	c.route(in, st.Called)
}

// digits returns s if it has only the digits 0 to 9, or "".
func digits(s string) string {
	if strings.Trim(s, "0123456789") != "" {
		return ""
	}
	return s
}

// dialDPNSS makes an outgoing call on a DPNSS line. When the other PBX
// diverts the call (DVT in the NAM), D-PBX clears it and calls the new
// destination, with the diversion (ND1301 section 11, 2.3.5).
//
//   - num: the destination digits.
func (c *Channel) dialDPNSS(ctx context.Context, s *span, num string, opts module.DialOptions) (module.Leg, error) {
	if digits(num) == "" {
		return nil, &module.DialError{Cause: 28, Text: "dpnss: the number must be digits"}
	}
	if opts.Mode == media.ModeData {
		return nil, &module.DialError{Cause: 65, Text: "dpnss: only telephony"}
	}
	from := opts.From
	if from == "" {
		from = opts.Caller.User
	}
	st := dpnss.Setup{Called: num, Calling: digits(from), Diverted: digits(opts.Caller.Diverted),
		Divert: dpnssReasons[opts.Caller.DivertReason]}
	if !opts.Hide {
		st.Name = opts.Caller.Name
	}
	if st.Diverted != "" && st.Divert == dpnss.DivertNone {
		st.Divert = dpnss.DivertImmediate
	}
	glare, hops := 0, 0
	for {
		call, err := s.dpnss.Originate(st)
		switch {
		case errors.Is(err, dpnss.ErrNoChannel):
			return nil, &module.DialError{Cause: 34, Text: err.Error()}
		case err != nil:
			return nil, &module.DialError{Cause: 38, Text: err.Error()}
		}
		ev, err := c.waitDPNSS(ctx, call)
		if err != nil {
			return nil, err
		}
		switch ev.Kind {
		case dpnss.Answered:
			b, err := s.line.B(call.Channel, false)
			if err != nil {
				call.Release(47)
				return nil, &module.DialError{Cause: 47, Text: err.Error()}
			}
			l := &leg{s: s, call: call, ch: call.Channel, b: b}
			go l.watch()
			return l, nil
		case dpnss.Glare:
			if glare++; glare == 3 {
				return nil, &module.DialError{Cause: 34, Text: "dpnss: the other PBX took the channels"}
			}
		case dpnss.Diverted:
			call.Release(16)
			if hops++; hops > maxDiversions || digits(ev.Target) == "" {
				return nil, &module.DialError{Cause: 3, Text: "dpnss: too many diversions"}
			}
			st.Diverted, st.Divert, st.Called = st.Called, ev.Divert, ev.Target
		}
	}
}

// waitDPNSS waits for the answer, a glare or a diversion of an outgoing
// call. A release or the end of ctx is an error.
func (c *Channel) waitDPNSS(ctx context.Context, call *dpnss.Call) (dpnss.Event, error) {
	for {
		select {
		case ev := <-call.Events():
			switch ev.Kind {
			case dpnss.Answered, dpnss.Glare, dpnss.Diverted:
				return ev, nil
			case dpnss.Released:
				return ev, &module.DialError{Cause: int(ev.Cause), Text: fmt.Sprintf("released, cause %d", ev.Cause)}
			}
		case <-ctx.Done():
			call.Release(16)
			return dpnss.Event{}, &module.DialError{Cause: 16, Text: ctx.Err().Error()}
		}
	}
}

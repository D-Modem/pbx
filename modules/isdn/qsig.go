package isdn

import (
	"time"

	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/isdn/rose"
	"github.com/D-Modem/pbx/service/guard"
)

// mwiWait is the longest wait for the answer of the other PBX to a
// message waiting indication; a variable for the tests.
var mwiWait = 10 * time.Second

// The diversion reasons of guard.Caller and of ECMA-174.
var divertReasons = map[string]int{
	guard.DivertUnconditional: rose.DivertCFU,
	guard.DivertBusy:          rose.DivertCFB,
	guard.DivertNoAnswer:      rose.DivertCFNR,
}

// setupFacility returns the facility element of a QSIG SETUP, or nil:
// the name of the caller (CallingName, ECMA-164) and, for a forwarded
// call, the user that forwarded it (DivertingLegInformation2,
// ECMA-174).
//
//   - caller: the caller of the call.
//   - hide: the caller asks for privacy. The far end gets "presentation
//     restricted" and no name.
func (s *span) setupFacility(caller guard.Caller, hide bool) []byte {
	if !s.qsig {
		return nil
	}
	var cs []rose.Component
	if caller.Name != "" || hide {
		n := rose.Name{Text: caller.Name}
		if hide {
			n = rose.Name{Restricted: true}
		}
		cs = append(cs, rose.Component{Kind: rose.Invoke, InvokeID: nextInvoke(), Code: rose.CallingName, Arg: n.Append(nil)})
	}
	if caller.Diverted != "" {
		d := rose.Diversion{Counter: 1, Reason: divertReasons[caller.DivertReason], Diverting: caller.Diverted}
		cs = append(cs, rose.Component{Kind: rose.Invoke, InvokeID: nextInvoke(), Code: rose.DivertingLegInformation2, Arg: d.Append(nil)})
	}
	if cs == nil {
		return nil
	}
	return rose.QSIGFacility(cs...)
}

// readSetup sets the name of the caller and the diversion of the call
// from the facility element of a QSIG SETUP. A restricted name is not
// shown.
//
//   - caller: the caller to change.
//   - fac: the facility element; nil for none.
func (s *span) readSetup(caller *guard.Caller, fac []byte) {
	if !s.qsig {
		return
	}
	if c, ok := rose.Find(fac, rose.Invoke, rose.CallingName); ok {
		if n, err := rose.ParseName(c.Arg); err == nil && !n.Restricted {
			caller.Name = n.Text
		}
	}
	if c, ok := rose.Find(fac, rose.Invoke, rose.DivertingLegInformation2); ok {
		if d, err := rose.ParseDiversion(c.Arg); err == nil {
			caller.Diverted = d.Diverting
			for r, v := range divertReasons {
				if v == d.Reason {
					caller.DivertReason = r
				}
			}
		}
	}
}

// SetMessageWaiting sends the message waiting lamp of a voicemail box
// to the phone of the other PBX that the "mwi" setting of a QSIG span
// gives (module.MessageWaiting). It does not wait.
func (c *Channel) SetMessageWaiting(user string, newMsgs, _ int) {
	for _, s := range c.spans {
		if num, ok := s.cfg.MWI[user]; ok {
			go s.sendMWI(num, newMsgs)
		}
	}
}

// sendMWI sends MWIActivate or MWIDeactivate in a call independent
// signalling connection, and ends it when the other PBX answers. The
// indications of a span go one at a time, in order.
//
//   - num: the number of the phone on the other PBX.
//   - n: the number of new messages; 0 turns the lamp off.
func (s *span) sendMWI(num string, n int) {
	s.mwiMu.Lock()
	defer s.mwiMu.Unlock()
	op, arg := rose.MWIActivate, rose.MWI{User: num, Count: n}
	if n == 0 {
		op, arg.Count = rose.MWIDeactivate, -1
	}
	id := nextInvoke()
	fac := rose.QSIGFacility(rose.Component{Kind: rose.Invoke, InvokeID: id, Code: op, Arg: arg.Append(nil)})
	call, err := s.q931.Signal(q931.Setup{Called: number(num), Facility: fac})
	if err != nil {
		s.log.Warn("isdn: message waiting", "number", num, "err", err)
		return
	}
	t := time.NewTimer(mwiWait)
	defer t.Stop()
	for {
		select {
		case ev := <-call.Events():
			if r, ok := rose.FindID(ev.Facility, id); ok && r.Kind != rose.Result {
				s.log.Warn("isdn: the other PBX refused the message waiting indication", "number", num, "error", r.Code)
			}
			switch ev.Kind {
			case q931.Answered:
				call.Release(16)
				return
			case q931.Released:
				return
			}
		case <-t.C:
			s.log.Warn("isdn: no answer to the message waiting indication", "number", num)
			call.Release(102) // recovery on timer expiry
			return
		}
	}
}

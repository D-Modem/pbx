package isdn

import (
	"time"

	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/isdn/rose"
)

// mwiWait is the longest wait for the answer of the other PBX to a
// message waiting indication; a variable for the tests.
var mwiWait = 10 * time.Second

// nameFacility returns the facility element of a QSIG SETUP with the
// name of the caller (CallingName, ECMA-164), or nil.
//
//   - name: the caller ID name; "" for none.
//   - hide: the caller asks for privacy. The far end gets "presentation
//     restricted" and no name.
func (s *span) nameFacility(name string, hide bool) []byte {
	if !s.qsig || (name == "" && !hide) {
		return nil
	}
	n := rose.Name{Text: name}
	if hide {
		n = rose.Name{Restricted: true}
	}
	return rose.QSIGFacility(rose.Component{Kind: rose.Invoke, InvokeID: nextInvoke(), Code: rose.CallingName, Arg: n.Append(nil)})
}

// callingName returns the name of the caller in the facility element of
// a QSIG SETUP, or "". A restricted name is not shown.
func (s *span) callingName(fac []byte) string {
	if !s.qsig {
		return ""
	}
	c, ok := rose.Find(fac, rose.Invoke, rose.CallingName)
	if !ok {
		return ""
	}
	n, err := rose.ParseName(c.Arg)
	if err != nil || n.Restricted {
		return ""
	}
	return n.Text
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

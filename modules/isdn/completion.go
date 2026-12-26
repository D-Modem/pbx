package isdn

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/isdn/rose"
)

// invokeIDs gives the invoke IDs of the ROSE operations of the channel.
var invokeIDs atomic.Int32

// nextInvoke returns a new invoke ID, 1 to 32767.
func nextInvoke() int { return int(invokeIDs.Add(1)&0x7fff) | 1 }

// errCCEnded is the end of the call completion link before the called
// user was free.
var errCCEnded = errors.New("isdn: the network ended the call completion")

// ccbsT is the user side of call completion on a point to point line
// (CCBS-T and CCNR-T, ETSI EN 300 359 and EN 301 065). It implements
// module.Completion.
type ccbsT struct {
	c        *Channel
	s        *span
	st       q931.Setup // the SETUP of the first call
	noAnswer bool

	mu   sync.Mutex
	link *q931.Call // the REGISTER call reference, or nil
}

// offersCC tells if a facility element has the CCBS-T-Available
// invoke of the network.
func offersCC(fac []byte) bool {
	_, ok := rose.Find(fac, rose.Invoke, rose.CCBSTAvailable)
	return ok
}

// completion returns the call completion of a failed call, or nil if
// the span does not use it or the network did not offer it.
//
//   - st: the SETUP of the call.
//   - fac: the facility element of the DISCONNECT, or of the ALERTING
//     for no answer.
//   - noAnswer: the call was not answered; false for busy.
func (c *Channel) completion(s *span, st q931.Setup, fac []byte, noAnswer bool) module.Completion {
	if !s.cfg.CallCompletion || !offersCC(fac) {
		return nil
	}
	return &ccbsT{c: c, s: s, st: st, noAnswer: noAnswer}
}

// NoAnswer tells if the offer is for no answer (CCNR-T).
func (cc *ccbsT) NoAnswer() bool { return cc.noAnswer }

// request returns the facility element of the CCBS-T or CCNR-T request.
//
//   - id: the invoke ID.
func (cc *ccbsT) request(id int) []byte {
	op := rose.CCBSTRequest
	if cc.noAnswer {
		op = rose.CCNRTRequest
	}
	bc := cc.st.Bearer.Append(nil)
	req := rose.CCRequest{Destination: text(cc.st.Called), Bearer: append([]byte{q931.IEBearer, byte(len(bc))}, bc...)}
	if n := cc.st.Calling; n != nil {
		req.Originating = text(*n)
	}
	return rose.Facility(rose.Component{Kind: rose.Invoke, InvokeID: id, Code: op, Arg: req.Append(nil)})
}

// Wait sends REGISTER with the request and returns nil when the network
// sends CCBS-T-RemoteUserFree. When ctx ends, it releases the link.
func (cc *ccbsT) Wait(ctx context.Context) error {
	id := nextInvoke()
	link, err := cc.s.q931.Register(cc.request(id))
	if err != nil {
		return err
	}
	cc.mu.Lock()
	cc.link = link
	cc.mu.Unlock()
	accepted := false
	for {
		select {
		case ev := <-link.Events():
			if c, ok := rose.FindID(ev.Facility, id); ok && !accepted {
				if c.Kind != rose.Result {
					cc.Cancel()
					return fmt.Errorf("isdn: call completion refused: %s", c.Code)
				}
				accepted = true
				cc.s.log.Info("isdn: call completion accepted", "number", text(cc.st.Called), "ccnr", cc.noAnswer)
			}
			if _, ok := rose.Find(ev.Facility, rose.Invoke, rose.CCBSTRemoteUserFree); ok {
				return nil
			}
			if ev.Kind == q931.Released {
				return errCCEnded
			}
		case <-ctx.Done():
			cc.Cancel()
			return ctx.Err()
		}
	}
}

// Recall sends the SETUP of the recall, with the CCBS-T-Call invoke.
//
//   - formats: not used: the span has one G.711 law.
func (cc *ccbsT) Recall(ctx context.Context, _ []media.Format) (module.Leg, error) {
	st := cc.st
	st.Channel = 0
	st.Facility = rose.Facility(rose.Component{Kind: rose.Invoke, InvokeID: nextInvoke(), Code: rose.CCBSTCall})
	return cc.c.dial(ctx, cc.s, st, false)
}

// Cancel releases the link, if it is up.
func (cc *ccbsT) Cancel() {
	cc.mu.Lock()
	link := cc.link
	cc.link = nil
	cc.mu.Unlock()
	if link != nil {
		link.Release(16)
	}
}

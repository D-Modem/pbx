package ppp

import "time"

// negotiator is the part of a control protocol that knows its
// options. LCP and IPCP implement it, and fsm runs the packets.
type negotiator interface {
	// request returns the options of the next Configure-Request.
	request() []option
	// check examines a Configure-Request of the peer. It returns
	// codeConfAck and the options, or codeConfNak or codeConfRej and
	// the options to send back.
	check(opts []option) (byte, []option)
	// nak changes the options after a Configure-Nak.
	nak(opts []option)
	// reject removes options after a Configure-Reject.
	reject(opts []option)
	// up tells that the protocol is open. down tells that it is not
	// open any more.
	up()
	down()
	// extra handles a code that the automaton does not know, for
	// example the LCP Echo-Request. It returns false if it does not
	// know the code either.
	extra(c control) bool
}

// The states of the automaton (RFC 1661 section 4.2). The states
// Initial and Starting are outside fsm: the link loop starts each
// protocol when the layer below is up.
const (
	stateClosed = iota
	stateReqSent
	stateAckRcvd
	stateAckSent
	stateOpened
	stateClosing
	stateStopped
)

// restartTime is the restart timer of RFC 1661 section 4.6.
const restartTime = 3 * time.Second

// The counters of RFC 1661 section 4.6.
const (
	maxConfigure = 10
	maxTerminate = 2
	maxFailure   = 5
)

// fsm is the option negotiation automaton of RFC 1661 for one control
// protocol. One goroutine, the link loop, calls all its methods.
type fsm struct {
	proto    uint16
	n        negotiator
	send     func(proto uint16, c control)
	restart  time.Duration // the restart timer
	state    int
	id       byte      // the identifier of the last request that fsm sent
	retries  int       // the restart counter
	deadline time.Time // when the restart timer expires; zero if it is off
	failures int       // the Configure-Nak and Configure-Reject packets since the last Ack
	finished bool      // the protocol stopped: closed by either side, or no answer
}

// newFSM makes an automaton in the state Closed.
//
//   - proto: the protocol number, for example ProtoLCP.
//   - n: the options of the protocol.
//   - send: sends a control packet on the link.
//   - restart: the restart timer.
func newFSM(proto uint16, n negotiator, send func(uint16, control), restart time.Duration) *fsm {
	return &fsm{proto: proto, n: n, send: send, restart: restart}
}

// open starts the negotiation: it sends a Configure-Request.
func (f *fsm) open(now time.Time) {
	f.retries, f.failures = maxConfigure, 0
	f.finished = false
	f.sendRequest(now)
	f.state = stateReqSent
}

// close sends a Terminate-Request. The protocol is finished when the
// peer answers, or after maxTerminate tries.
func (f *fsm) close(now time.Time) {
	switch f.state {
	case stateClosed, stateStopped, stateClosing:
		return
	case stateOpened:
		f.n.down()
	}
	f.retries = maxTerminate
	f.state = stateClosing
	f.sendTerminate(now)
}

// sendRequest sends a Configure-Request with a new identifier.
func (f *fsm) sendRequest(now time.Time) {
	f.id++
	f.send(f.proto, control{code: codeConfReq, id: f.id, data: appendOptions(nil, f.n.request())})
	f.deadline = now.Add(f.restart)
}

// sendTerminate sends a Terminate-Request.
func (f *fsm) sendTerminate(now time.Time) {
	f.id++
	f.send(f.proto, control{code: codeTermReq, id: f.id})
	f.deadline = now.Add(f.restart)
}

// stop ends the protocol: the timer stops and finished is set.
func (f *fsm) stop(state int) {
	f.state, f.deadline, f.finished = state, time.Time{}, true
}

// tick runs the restart timer.
func (f *fsm) tick(now time.Time) {
	if f.deadline.IsZero() || now.Before(f.deadline) {
		return
	}
	f.retries--
	switch f.state {
	case stateReqSent, stateAckRcvd, stateAckSent:
		if f.retries <= 0 {
			f.stop(stateStopped) // the peer does not answer
			return
		}
		if f.state == stateAckRcvd {
			f.state = stateReqSent
		}
		f.sendRequest(now)
	case stateClosing:
		if f.retries <= 0 {
			f.stop(stateClosed)
			return
		}
		f.sendTerminate(now)
	default:
		f.deadline = time.Time{}
	}
}

// input handles one control packet from the peer.
func (f *fsm) input(c control, now time.Time) {
	if f.state == stateClosed || f.state == stateStopped {
		// RFC 1661: a closed protocol answers a request with
		// Terminate-Ack and drops the other packets.
		if c.code == codeConfReq || c.code == codeTermReq {
			f.send(f.proto, control{code: codeTermAck, id: c.id})
		}
		return
	}
	switch c.code {
	case codeConfReq:
		f.configureRequest(c, now)
	case codeConfAck:
		if c.id != f.id || f.state == stateClosing {
			return // an old or a crossed answer
		}
		f.failures = 0
		switch f.state {
		case stateReqSent:
			f.state, f.retries = stateAckRcvd, maxConfigure
		case stateAckSent:
			f.state, f.deadline = stateOpened, time.Time{}
			f.n.up()
		case stateAckRcvd, stateOpened:
			f.renegotiate(now)
		}
	case codeConfNak, codeConfRej:
		if c.id != f.id || f.state == stateClosing {
			return
		}
		opts, err := parseOptions(c.data)
		if err != nil {
			return
		}
		if c.code == codeConfNak {
			f.n.nak(opts)
		} else {
			f.n.reject(opts)
		}
		if f.state == stateClosing {
			return // the negotiator closed the protocol
		}
		if f.failures++; f.failures > maxFailure {
			f.close(now) // the two sides do not agree (RFC 1661 section 4.6)
			return
		}
		if f.state == stateOpened {
			f.n.down()
		}
		if f.state != stateAckSent {
			f.state = stateReqSent
		}
		f.sendRequest(now)
	case codeTermReq:
		if f.state == stateOpened {
			f.n.down()
		}
		f.send(f.proto, control{code: codeTermAck, id: c.id})
		f.stop(stateStopped)
	case codeTermAck:
		switch f.state {
		case stateClosing:
			f.stop(stateClosed)
		case stateAckRcvd:
			f.state = stateReqSent
		case stateOpened:
			f.renegotiate(now)
		}
	case codeCodeRej:
		// A rejected code that the automaton needs means that the
		// peer cannot run this protocol.
		if len(c.data) > 0 && c.data[0] >= codeConfReq && c.data[0] <= codeCodeRej {
			f.close(now)
		}
	default:
		if !f.n.extra(c) {
			f.send(f.proto, control{code: codeCodeRej, id: c.id, data: c.append(nil)})
		}
	}
}

// configureRequest handles a Configure-Request of the peer.
func (f *fsm) configureRequest(c control, now time.Time) {
	if f.state == stateClosing {
		return
	}
	if f.state == stateOpened {
		f.renegotiate(now) // the peer negotiates again
	}
	opts, err := parseOptions(c.data)
	code, reply := byte(codeConfRej), []option(nil)
	if err == nil {
		code, reply = f.n.check(opts)
	}
	f.send(f.proto, control{code: code, id: c.id, data: appendOptions(nil, reply)})
	switch {
	case code == codeConfAck && f.state == stateAckRcvd:
		f.state, f.deadline = stateOpened, time.Time{}
		f.n.up()
	case code == codeConfAck:
		f.state = stateAckSent
	case f.state == stateAckSent:
		f.state = stateReqSent
	}
}

// renegotiate goes back from Opened (or AckRcvd) to ReqSent and sends a
// new request.
func (f *fsm) renegotiate(now time.Time) {
	if f.state == stateOpened {
		f.n.down()
	}
	f.retries = maxConfigure
	f.state = stateReqSent
	f.sendRequest(now)
}

// opened tells if the protocol is open.
func (f *fsm) opened() bool { return f.state == stateOpened }

package sip

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// T.38 pass-through: when the far end of a call sends a re-INVITE with
// a T.38 stream (m=image udptl t38), the bridge of the call asks the
// other leg to change to T.38 too. If it agrees, the two legs change,
// and the bridge relays the UDPTL packets with no change. The UDPTL
// packets use the RTP socket of the call.

// The times of a change to T.38.
const (
	t38ListenWait = 2 * time.Second  // for a bridge to take the request
	t38AnswerWait = 30 * time.Second // for the other leg to answer
)

// errNoT38 tells that the call cannot change to T.38: T.38 is off, no
// bridge takes the request, or the other leg refuses it.
var errNoT38 = errors.New("sip: no T.38 for this call")

// t38Enabled tells if the channel does T.38 pass-through (the "t38"
// setting; default true).
func (c *Channel) t38Enabled() bool { return c.cfg.T38 == nil || *c.cfg.T38 }

// t38Requests returns the channel of the T.38 requests of a new stream,
// or nil if T.38 is off.
func (c *Channel) t38Requests() chan module.T38Switch {
	if !c.t38Enabled() {
		return nil
	}
	return make(chan module.T38Switch)
}

// dialogFns are the functions that send requests in the dialog of a
// stream, for a re-INVITE from D-PBX.
type dialogFns struct {
	do     func(context.Context, *sip.Request) (*sip.Response, error) // sends a request and waits for the final response
	write  func(*sip.Request) error                                   // sends a request with no transaction (ACK)
	target sip.Uri                                                    // the Contact of the far end
}

// faxOffer handles a re-INVITE with a T.38 offer from the far end. It
// gives the request to the bridge of the call and returns the SDP
// answer. The caller checked the CSeq.
//
//   - ctx: ends the wait for the bridge.
//   - offer: the offer with its T.38 stream.
func (s *stream) faxOffer(ctx context.Context, offer *sdp.Session) ([]byte, error) {
	s.mu.Lock()
	ch, fax, local := s.t38, s.fax, s.local
	s.mu.Unlock()
	if fax {
		// The call is in T.38 already, for example a refresh.
		return local.Marshal(), nil
	}
	if ch == nil {
		return nil, errNoT38
	}
	type reply struct {
		p  module.T38Params
		ok bool
	}
	done := make(chan reply, 1)
	sw := module.T38Switch{Params: module.T38Params{Attrs: offer.Image.Attrs},
		Reply: func(p module.T38Params, ok bool) { done <- reply{p, ok} }}
	select {
	case ch <- sw:
	case <-time.After(t38ListenWait):
		return nil, errNoT38 // no bridge, or the other leg has no T.38
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var r reply
	select {
	case r = <-done:
	case <-time.After(t38AnswerWait + time.Second):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if !r.ok {
		return nil, errNoT38
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	answer := faxSDP(s.local, offer, r.p)
	s.startFax(offer.Image.Addr, answer)
	return answer.Marshal(), nil
}

// faxSDP makes the SDP of D-PBX for the T.38 stream: the T.38 stream on
// the RTP port, and the other m= lines of the offer refused (also its
// audio stream).
//
//   - cur: the current SDP of D-PBX.
//   - offer: the T.38 offer, or nil for an offer from D-PBX.
//   - p: the T.38 parameters.
func faxSDP(cur, offer *sdp.Session, p module.T38Params) *sdp.Session {
	next := &sdp.Session{Origin: cur.Origin, ID: cur.ID, Version: version(cur) + 1, Addr: cur.Addr,
		Image: &sdp.Image{Index: 1, Addr: cur.Addr, Attrs: p.Attrs}}
	if offer == nil {
		// The audio stream stays as the first m= line, with port 0.
		next.Other = []sdp.Other{{Index: 0, Media: "audio", Proto: protoOr(cur.Proto), Fmt: cur.Fmt()}}
		return next
	}
	next.Image.Index = offer.Image.Index
	next.Other = append(next.Other, offer.Other...)
	if len(offer.Codecs) > 0 {
		next.Other = append(next.Other, sdp.Other{Index: offer.Index, Media: "audio", Proto: protoOr(offer.Proto), Fmt: offer.Fmt()})
	}
	return next
}

// protoOr returns the transport of an m= line, or RTP/AVP if empty.
func protoOr(p string) string {
	if p == "" {
		return sdp.AVP
	}
	return p
}

// startFax changes the stream to T.38. s.mu is held.
//
//   - remote: the UDPTL address of the far end.
//   - local: the new SDP of D-PBX.
func (s *stream) startFax(remote netip.AddrPort, local *sdp.Session) {
	s.fax, s.local = true, local
	if remote.IsValid() && !remote.Addr().IsUnspecified() {
		s.rtp.Move(remote)
	}
}

// switchT38 asks the far end of the stream to change to T.38 with a
// re-INVITE (module.FaxRelay). It returns the T.38 parameters of the
// answer.
//
//   - p: the parameters of the other leg.
func (s *stream) switchT38(ctx context.Context, p module.T38Params) (module.T38Params, error) {
	s.mu.Lock()
	fns, local, contact := s.dialog, s.local, s.ep.contactHeader()
	s.mu.Unlock()
	if fns.do == nil {
		return module.T38Params{}, errNoT38
	}
	offer := faxSDP(local, nil, p)
	req := sip.NewRequest(sip.INVITE, fns.target)
	req.SetBody(offer.Marshal())
	req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	req.AppendHeader(contact.Clone())
	ctx, cancel := context.WithTimeout(ctx, t38AnswerWait)
	defer cancel()
	res, err := fns.do(ctx, req)
	if err != nil {
		return module.T38Params{}, err
	}
	if res.StatusCode != 200 {
		return module.T38Params{}, fmt.Errorf("%w: %d %s", errNoT38, res.StatusCode, res.Reason)
	}
	ack := sip.NewRequest(sip.ACK, fns.target)
	ack.AppendHeader(contact.Clone())
	if err := fns.write(ack); err != nil {
		return module.T38Params{}, err
	}
	answer, err := sdp.Parse(res.Body())
	if err != nil || answer.Image == nil {
		// The far end answered with audio: it has no T.38.
		return module.T38Params{}, fmt.Errorf("%w: the answer has no T.38 stream", errNoT38)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startFax(answer.Image.Addr, offer)
	return module.T38Params{Attrs: answer.Image.Attrs}, nil
}

// T38Switches returns the requests of the phone to change to T.38
// (module.FaxRelay). It is nil before the answer or with T.38 off.
func (c *call) T38Switches() <-chan module.T38Switch {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stream == nil {
		return nil
	}
	return c.stream.t38
}

// SwitchT38 asks the phone to change to T.38 (module.FaxRelay).
func (c *call) SwitchT38(ctx context.Context, p module.T38Params) (module.T38Params, error) {
	c.mu.Lock()
	st := c.stream
	c.mu.Unlock()
	if st == nil {
		return module.T38Params{}, errNoT38
	}
	return st.switchT38(ctx, p)
}

// FaxMedia returns the UDPTL packets of the call (module.FaxRelay).
func (c *call) FaxMedia() media.PacketEndpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rtp
}

// T38Switches returns the requests of the far end to change to T.38
// (module.FaxRelay).
func (l *leg) T38Switches() <-chan module.T38Switch { return l.stream.t38 }

// SwitchT38 asks the far end to change to T.38 (module.FaxRelay).
func (l *leg) SwitchT38(ctx context.Context, p module.T38Params) (module.T38Params, error) {
	return l.stream.switchT38(ctx, p)
}

// FaxMedia returns the UDPTL packets of the leg (module.FaxRelay).
func (l *leg) FaxMedia() media.PacketEndpoint { return l.rtp }

// The calls and legs of SIP can change to T.38.
var (
	_ module.FaxRelay = (*call)(nil)
	_ module.FaxRelay = (*leg)(nil)
)

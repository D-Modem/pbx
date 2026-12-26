package sip

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/emiago/sipgo/sip"
)

// The event and the body type of call completion (RFC 6910).
const (
	evCallCompletion = "call-completion"
	ctCallCompletion = "application/call-completion"
)

// ccExpire is the time of a call completion subscription. Tests change
// it.
var ccExpire = 30 * time.Minute

// errCCEnded is the end of a call completion subscription before the
// number was free.
var errCCEnded = errors.New("sip: the far end ended the call completion")

// ccOffer is the Call-Info of a response that offers call completion:
// <uri>;purpose=call-completion;m=BS.
type ccOffer struct {
	monitor sip.Uri // the monitor: the request URI of the SUBSCRIBE
	mode    string  // "BS" (busy) or "NR" (no reply)
}

// parseCCOffer returns the call completion offer of a response, if it
// has one.
//
//   - res: a failure response, or a 18x response for no reply.
func parseCCOffer(res *sip.Response) (ccOffer, bool) {
	if res == nil {
		return ccOffer{}, false
	}
	for _, h := range res.GetHeaders("Call-Info") {
		for _, v := range splitHeader(h.Value()) {
			uri, params, ok := cutAngle(v)
			if !ok || !strings.EqualFold(paramOf(params, "purpose"), evCallCompletion) {
				continue
			}
			var u sip.Uri
			if sip.ParseUri(uri, &u) != nil {
				continue
			}
			mode := strings.ToUpper(paramOf(params, "m"))
			if mode == "" {
				mode = "BS"
			}
			if mode == "BS" || mode == "NR" {
				return ccOffer{monitor: u, mode: mode}, true
			}
		}
	}
	return ccOffer{}, false
}

// splitHeader splits a header value at the commas that are not in
// angle brackets or quotes.
func splitHeader(v string) []string {
	var out []string
	depth, quoted, start := 0, false, 0
	for i := range len(v) {
		switch c := v[i]; {
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '<':
			depth++
		case c == '>':
			depth--
		case c == ',' && depth == 0:
			out = append(out, strings.TrimSpace(v[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(v[start:]))
}

// cutAngle splits "<uri>;params" into the URI and the parameters.
func cutAngle(v string) (uri, params string, ok bool) {
	rest, ok := strings.CutPrefix(v, "<")
	if !ok {
		return "", "", false
	}
	uri, params, ok = strings.Cut(rest, ">")
	return uri, params, ok
}

// paramOf returns the value of a parameter in ";a=b;c=d", or "".
func paramOf(params, name string) string {
	for p := range strings.SplitSeq(params, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(k, name) {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// ccState is the state in a call-completion NOTIFY.
type ccState struct {
	state  string  // "queued" or "ready"
	recall sip.Uri // the cc-URI of a ready state, or the zero URI
	ended  bool    // Subscription-State: terminated
}

// parseCCBody reads the body of a call-completion NOTIFY: lines
// "cc-state: ready" and "cc-URI: <sip:...>".
func parseCCBody(body []byte) ccState {
	var s ccState
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "cc-state":
			s.state = strings.ToLower(v)
		case "cc-uri":
			var u sip.Uri
			if sip.ParseUri(strings.Trim(v, "<>"), &u) == nil {
				s.recall = u
			}
		}
	}
	return s
}

// ccAgent is the caller side of a call completion through a trunk
// (RFC 6910). It implements module.Completion.
type ccAgent struct {
	c     *Channel
	ep    *endpoint
	t     *trunk
	offer ccOffer
	user  string             // the number of the first call
	opts  module.DialOptions // the options of the first call
	ready chan ccState       // the states of the NOTIFY requests

	mu     sync.Mutex
	callID string  // the Call-ID of the subscription, or "" before it
	from   sip.Uri // the From address of the subscription
	tag    string  // the From tag
	toTag  string  // the To tag of the 2xx
	cseq   uint32  // the last CSeq of the subscription
	recall sip.Uri // the cc-URI of the ready state
	done   bool    // the subscription ended
}

// completion returns the call completion of a failed trunk call, or nil
// if the response did not offer it.
//
//   - ep, t: the network and the trunk of the call.
//   - req: the INVITE of the call.
//   - res: the response with the Call-Info.
//   - opts: the options of the call.
func (c *Channel) completion(ep *endpoint, t *trunk, req *sip.Request, res *sip.Response, opts module.DialOptions) module.Completion {
	if t == nil || !t.cfg.CallCompletion {
		return nil
	}
	offer, ok := parseCCOffer(res)
	if !ok {
		return nil
	}
	return &ccAgent{c: c, ep: ep, t: t, offer: offer, user: req.Recipient.User, opts: opts, ready: make(chan ccState, 4)}
}

// NoAnswer tells if the offer is for no reply.
func (a *ccAgent) NoAnswer() bool { return a.offer.mode == "NR" }

// Wait subscribes to the monitor and returns nil when the number is
// free. When ctx ends, it removes the subscription.
func (a *ccAgent) Wait(ctx context.Context) error {
	a.mu.Lock()
	a.callID, a.tag = sip.GenerateTagN(32), sip.GenerateTagN(16)
	a.from = a.t.fromUri(fromOrAnonymous(a.t.callerID(a.opts)))
	a.mu.Unlock()
	a.c.ccSubs.Store(a.callID, a)
	defer a.c.ccSubs.Delete(a.callID)

	if err := a.subscribe(ctx, int(ccExpire/time.Second)); err != nil {
		return err
	}
	for {
		select {
		case s := <-a.ready:
			if s.state == "ready" {
				a.mu.Lock()
				a.recall = s.recall
				a.mu.Unlock()
				return nil
			}
			if s.ended {
				a.end()
				return errCCEnded
			}
		case <-ctx.Done():
			a.Cancel()
			return ctx.Err()
		}
	}
}

// subscribe sends a SUBSCRIBE of the subscription. Expires 0 removes it.
func (a *ccAgent) subscribe(ctx context.Context, expires int) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	a.mu.Lock()
	a.cseq++
	req := sip.NewRequest(sip.SUBSCRIBE, a.offer.monitor)
	callID := sip.CallIDHeader(a.callID)
	req.AppendHeader(&callID)
	from := &sip.FromHeader{Address: a.from}
	from.Params.Add("tag", a.tag)
	req.AppendHeader(from)
	to := &sip.ToHeader{Address: a.offer.monitor}
	if a.toTag != "" {
		to.Params = sip.NewParams()
		to.Params.Add("tag", a.toTag)
	}
	req.AppendHeader(to)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: a.cseq, MethodName: sip.SUBSCRIBE})
	a.mu.Unlock()
	req.AppendHeader(a.ep.contactHeader())
	req.AppendHeader(sip.NewHeader("Event", evCallCompletion))
	req.AppendHeader(sip.NewHeader("Accept", ctCallCompletion))
	req.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	a.t.route(req)

	res, err := a.ep.client.Do(ctx, req)
	if err == nil && res != nil && (res.StatusCode == 401 || res.StatusCode == 407) {
		res, err = a.ep.client.DoDigestAuth(ctx, req, res, a.t.digest())
	}
	switch {
	case err != nil:
		return err
	case res == nil:
		return errors.New("sip: SUBSCRIBE: no response")
	case !res.IsSuccess():
		return fmt.Errorf("sip: SUBSCRIBE: %d %s", res.StatusCode, res.Reason)
	}
	a.mu.Lock()
	if to := res.To(); to != nil {
		a.toTag, _ = to.Params.Get("tag")
	}
	a.mu.Unlock()
	return nil
}

// Recall calls the number again through the trunk, to the cc-URI of
// the monitor if it gave one. The INVITE tells that it is the call
// completion call.
//
//   - formats: the formats that the leg can use.
func (a *ccAgent) Recall(ctx context.Context, formats []media.Format) (module.Leg, error) {
	opts := a.opts
	opts.Formats = formats
	a.mu.Lock()
	recall := a.recall
	a.mu.Unlock()
	info := fmt.Sprintf("<%s>;purpose=%s;m=%s", a.offer.monitor.String(), evCallCompletion, a.offer.mode)
	return a.c.dial(ctx, "sip:"+a.user+"@"+a.t.name, opts, func(req *sip.Request) {
		if recall.Host != "" {
			req.Recipient = recall
		}
		req.AppendHeader(sip.NewHeader("Call-Info", info))
	})
}

// Cancel removes the subscription, if it is active.
func (a *ccAgent) Cancel() {
	a.mu.Lock()
	active := a.callID != "" && !a.done
	a.done = true
	a.mu.Unlock()
	if active {
		if err := a.subscribe(context.Background(), 0); err != nil {
			a.c.log.Debug("sip: call completion: unsubscribe", "trunk", a.t.name, "err", err)
		}
	}
}

// end marks the subscription as ended by the monitor.
func (a *ccAgent) end() {
	a.mu.Lock()
	a.done = true
	a.mu.Unlock()
}

// onNotify handles a NOTIFY. Only the call-completion event of a
// subscription of a ccAgent is known; it must come from the trunk of
// the subscription.
func (c *Channel) onNotify(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	ip := sourceIP(req)
	if !c.admit(req, tx, ip) {
		return
	}
	var event string
	if ev := req.GetHeader("Event"); ev != nil {
		event = strings.ToLower(strings.TrimSpace(strings.Split(ev.Value(), ";")[0]))
	}
	if event != evCallCompletion {
		c.respond(req, tx, 489, "Bad Event")
		return
	}
	v, ok := c.ccSubs.Load(callID(req))
	if !ok {
		c.respond(req, tx, 481, "Subscription Does Not Exist")
		return
	}
	a := v.(*ccAgent)
	if t, _ := c.source(req.Source()); t != a.t {
		c.respond(req, tx, 403, "Forbidden")
		return
	}
	s := parseCCBody(req.Body())
	if st := req.GetHeader("Subscription-State"); st != nil {
		s.ended = strings.HasPrefix(strings.ToLower(strings.TrimSpace(st.Value())), "terminated")
	}
	c.respond(req, tx, 200, "OK")
	c.log.Info("sip: call completion", "trunk", a.t.name, "number", a.user, "state", s.state, "ended", s.ended)
	select {
	case a.ready <- s:
	default: // Wait reads only the first ready state
	}
}

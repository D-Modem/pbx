package sip

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/codec"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/guard"
)

// Dial makes an outgoing call and returns when the far end answers.
//
//   - target: "sip:user" calls a registered user. "sip:number@trunk"
//     calls a number through a configured trunk.
//   - opts: the options of the leg. A trunk call must pass the policy
//     and the limits of the trunk.
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	return c.dial(ctx, target, opts, nil)
}

// dial is Dial with a change to the INVITE of a trunk call.
//
//   - edit: changes the INVITE to the trunk before it goes, or nil.
func (c *Channel) dial(ctx context.Context, target string, opts module.DialOptions, edit func(*sip.Request)) (module.Leg, error) {
	user, trunkName, _ := strings.Cut(strings.TrimPrefix(target, "sip:"), "@")
	if user == "" {
		return nil, &module.DialError{Cause: 28, Text: "invalid target " + target}
	}

	var (
		req     *sip.Request
		t       *trunk
		latch   = true // learn the RTP address of phones; trunks are on public addresses
		trusted = false
		ep      *endpoint
	)
	if _, ok := c.tenants.byName[trunkName]; ok {
		user, trunkName = user+"@"+trunkName, "" // a user of a tenant
	}
	if trunkName != "" {
		var ok bool
		if t, ok = c.trunk(trunkName); !ok {
			return nil, &module.DialError{Cause: 3, Text: "no trunk " + trunkName}
		}
		if err := c.checkTenant(opts.Caller, "", trunkName); err != nil {
			return nil, &module.DialError{Cause: 21, Text: err.Error()}
		}
		if err := t.policy.Check(opts.Caller, user); err != nil {
			return nil, &module.DialError{Cause: 21, Text: err.Error()}
		}
		if err := t.limits.Start(); err != nil {
			return nil, &module.DialError{Cause: 34, Text: err.Error()}
		}
		req = c.trunkInvite(t, user, opts, edit)
		ep = c.endpointNamed(t.cfg.Network)
		latch, trusted = false, true
	} else {
		if err := c.checkTenant(opts.Caller, user, ""); err != nil {
			return nil, &module.DialError{Cause: 21, Text: err.Error()}
		}
		if c.isShared(user) {
			return c.dialShared(ctx, user, opts)
		}
		b, ok := c.binding(user)
		if !ok {
			return nil, &module.DialError{Cause: 20, Text: user + " is not registered"}
		}
		var err error
		if ep, req, err = c.phoneInvite(b, opts); err != nil {
			return nil, err
		}
	}

	// A phone of a local user can transfer; a trunk cannot.
	by := guard.Caller{Authenticated: true, User: user}
	if t == nil {
		by = c.phoneCaller(user)
	}
	ref := newReferable(by, t == nil)
	var id string
	if t == nil {
		// The lamp of the user blinks while the phone rings.
		id = callID(req)
		c.setDialog(user, id, dialogState{direction: dirRecipient, state: dlgEarly, peer: opts.From, parent: opts.Parent})
	}
	leg, err := c.invite(ctx, ep, req, t, opts, latch, trusted, ref)
	// A trunk server that does not answer: try the next servers of the
	// trunk, one time each.
	for tries := 1; t != nil && tries < t.hops.count() && ctx.Err() == nil; tries++ {
		he, ok := errors.AsType[*hopError](err)
		dest, perr := netip.ParseAddrPort(req.Destination())
		if !ok || perr != nil || !t.hops.failed(dest) {
			break
		}
		c.log.Warn("sip: trunk server failed; next server", "trunk", t.name, "err", he.err)
		req = c.trunkInvite(t, user, opts, edit)
		leg, err = c.invite(ctx, ep, req, t, opts, latch, trusted, newReferable(by, false))
	}
	if he, ok := errors.AsType[*hopError](err); ok {
		err = he.err
	}
	switch {
	case err != nil && t != nil:
		t.limits.Finish(0)
	case err != nil:
		c.setDialog(user, id, dialogState{direction: dirRecipient, state: dlgTerminated})
	case t == nil:
		if !leg.whileOpen(func() {
			leg.blfUser, leg.blfID = user, id
			c.setDialog(user, id, dialogState{direction: dirRecipient, state: dlgConfirmed, peer: opts.From, parent: opts.Parent})
		}) {
			c.setDialog(user, id, dialogState{direction: dirRecipient, state: dlgTerminated}) // the call ended at once
		}
	}
	return leg, err
}

// trunkInvite builds the INVITE of a call through a trunk, to the
// current server of the trunk.
//
//   - t: the trunk.
//   - user: the number to call.
//   - opts: the options of the leg.
//   - edit: changes the INVITE, or nil.
func (c *Channel) trunkInvite(t *trunk, user string, opts module.DialOptions, edit func(*sip.Request)) *sip.Request {
	req := c.newInvite(t.uri(user), t.fromUri(fromOrAnonymous(t.callerID(opts))))
	if h := t.contactHeader(c.endpointNamed(t.cfg.Network)); h != nil {
		req.AppendHeader(h)
	}
	t.addHeaders(req)
	t.route(req)
	if opts.Hide {
		hideCaller(req, true)
	}
	if edit != nil {
		edit(req)
	}
	return req
}

// hopError is an INVITE through a trunk that failed because the server
// did not answer, or was out of service. The call can go to the next
// server of the trunk.
type hopError struct{ err error }

func (e *hopError) Error() string { return e.err.Error() }
func (e *hopError) Unwrap() error { return e.err }

// unreachable tells if err shows that a server did not answer: a
// transaction timeout, or an error of the transport or the network.
func unreachable(err error) bool {
	_, netErr := errors.AsType[*net.OpError](err)
	return netErr || errors.Is(err, sip.ErrTransactionTimeout) || errors.Is(err, sip.ErrTransactionTransport)
}

// hopFailed returns err as a hopError if the call goes through a
// trunk, or else err.
func hopFailed(t *trunk, err error) error {
	if t == nil {
		return err
	}
	return &hopError{err}
}

// phoneCaller returns the user of a phone, with its tenant, as the
// transferrer of a leg to the phone.
func (c *Channel) phoneCaller(user string) guard.Caller {
	by := guard.Caller{Authenticated: true, User: user}
	if tn := tenantOfUser(user); tn != "" {
		by.Tenant, by.Context = tn, c.tenants.byName[tn].Context
	}
	return by
}

// phoneInvite builds the INVITE to one registered phone. It goes out
// on the network that the phone registered on, to the address that the
// REGISTER came from, so that it works behind NAT.
//
//   - b: the binding of the phone.
//   - opts: the options of the leg.
func (c *Channel) phoneInvite(b Binding, opts module.DialOptions) (*endpoint, *sip.Request, error) {
	var contact sip.Uri
	if err := sip.ParseUri(b.Contact, &contact); err != nil {
		return nil, nil, &module.DialError{Cause: 20, Text: "bad contact: " + err.Error()}
	}
	ep := c.endpointNamed(b.Network)
	req := c.newInvite(contact, sip.Uri{Scheme: "sip", User: fromOrAnonymous(opts.From), Host: ep.contactHost()})
	// The phone or ATA shows the name of the caller, also for a
	// waiting call: an ATA sends it in the Type II caller ID.
	req.From().DisplayName = displayName(opts.Caller.Name)
	req.SetDestination(b.Source)
	ringHeaders(req, opts, ep.contactHost())
	if opts.Hide {
		hideCaller(req, false)
	}
	return ep, req, nil
}

// forkResult is the end of the INVITE to one phone of a shared line.
type forkResult struct {
	leg    *leg
	err    error
	cancel context.CancelFunc
}

// dialShared rings all phones of a shared line at the same time, on a
// free appearance. The first phone that answers gets the call; the
// other phones get CANCEL. Each phone gets its own INVITE, with its own
// Call-ID.
//
//   - user: the shared line.
//   - opts: the options of the leg.
func (c *Channel) dialShared(ctx context.Context, user string, opts module.DialOptions) (module.Leg, error) {
	phones := c.reg.getAll(user)
	if len(phones) == 0 {
		return nil, &module.DialError{Cause: 20, Text: user + " is not registered"}
	}
	token := "ring:" + sip.GenerateTagN(16) // the appearance and the lamp of the call until a phone answers
	app, ok := c.takeAppearance(user, 0, "", token, fromOrAnonymous(opts.From), scaAlerting)
	if !ok {
		return nil, &module.DialError{Cause: 17, Text: user + " has no free appearance"}
	}
	c.setDialog(user, token, dialogState{direction: dirRecipient, state: dlgEarly, peer: opts.From, parent: opts.Parent})
	results := make(chan forkResult, len(phones))
	for _, b := range phones {
		fctx, cancel := context.WithCancel(ctx)
		go func() {
			ep, req, err := c.phoneInvite(b, opts)
			var l *leg
			if err == nil {
				l, err = c.invite(fctx, ep, req, nil, opts, true, false, newReferable(c.phoneCaller(user), true))
			}
			results <- forkResult{leg: l, err: err, cancel: cancel}
		}()
	}
	var win *leg
	var last error
	for range phones {
		r := <-results
		switch {
		case r.err != nil:
			r.cancel()
			last = r.err
			continue
		case win != nil:
			// Two phones answered at the same time: the later one ends.
			r.leg.Hangup(context.WithoutCancel(ctx), 16)
			r.cancel()
			continue
		}
		win = r.leg
		context.AfterFunc(win.dlg.Context(), r.cancel)
		// Stop the other phones, and end a late answer.
		go c.cancelForks(ctx, results, len(phones)-1)
		break
	}
	if win == nil {
		c.setDialog(user, token, dialogState{direction: dirRecipient, state: dlgTerminated})
		c.setAppearance(app, scaIdle, "", "")
		return nil, last
	}
	owner := ""
	if cont := win.dlg.InviteResponse.Contact(); cont != nil {
		owner = cont.Address.String()
	}
	if !win.whileOpen(func() {
		win.sca = c.setAppearance(app, scaActive, owner, win.ID())
		win.blfUser, win.blfID = user, win.ID()
		c.setDialog(user, win.ID(), dialogState{direction: dirRecipient, state: dlgConfirmed, peer: opts.From, parent: opts.Parent})
	}) {
		// The call ended at once.
		c.setAppearance(app, scaIdle, "", "")
		c.setDialog(user, win.ID(), dialogState{direction: dirRecipient, state: dlgTerminated})
	}
	// The ring token ends after the answer, so that the call does not
	// seem to end for a moment.
	c.setDialog(user, token, dialogState{direction: dirRecipient, state: dlgTerminated})
	return win, nil
}

// cancelForks waits for the other phones of a shared line after one
// answered. A phone that rings gets CANCEL, a phone that answered at
// the same time gets BYE.
//
//   - n: the number of results that are still to come.
func (c *Channel) cancelForks(ctx context.Context, results <-chan forkResult, n int) {
	for range n {
		r := <-results
		if r.leg != nil {
			r.leg.Hangup(context.WithoutCancel(ctx), 16)
		}
		r.cancel()
	}
}

// callerID returns the caller ID that a trunk sends: the fixed from_user
// of the trunk, unless the route chose the caller ID (KeepFrom) or the
// trunk has none.
func (t *trunk) callerID(opts module.DialOptions) string {
	if t.cfg.FromUser == "" || opts.KeepFrom {
		return opts.From
	}
	return t.cfg.FromUser
}

// ringHeaders adds the headers that tell a phone how to ring: auto
// answer for paging and intercom, or else the distinctive ring pattern
// of the call.
//
//   - req: the INVITE to the phone.
//   - opts: the options of the leg: AutoAnswer and Alert.
//   - host: the host of D-PBX, for the URI of Call-Info.
func ringHeaders(req *sip.Request, opts module.DialOptions, host string) {
	if opts.AutoAnswer {
		autoAnswer(req, host)
	} else if opts.Alert != "" {
		req.AppendHeader(sip.NewHeader("Alert-Info", opts.Alert))
	}
}

// autoAnswer adds the headers that ask a phone to answer at once.
// Phones read different headers: Answer-Mode (RFC 5373), Call-Info
// with answer-after (Grandstream, Yealink, Cisco, Snom), and
// Alert-Info with info=alert-autoanswer (Polycom).
//
//   - host: the host of D-PBX, for the URI of Call-Info.
func autoAnswer(req *sip.Request, host string) {
	req.AppendHeader(sip.NewHeader("Answer-Mode", "Auto"))
	req.AppendHeader(sip.NewHeader("Call-Info", "<sip:"+host+">;answer-after=0"))
	req.AppendHeader(sip.NewHeader("Alert-Info", "<http://127.0.0.1/autoanswer>;info=alert-autoanswer;delay=0"))
}

// anonymousURI is the From address of a call with privacy (RFC 3323
// section 4.1.1.3).
var anonymousURI = sip.Uri{Scheme: "sip", User: "anonymous", Host: "anonymous.invalid"}

// hideCaller hides the caller ID of an INVITE (RFC 3323 and RFC 3325).
// From becomes anonymous, and "Privacy: id" asks the far end to show
// no caller ID. A trunk gets the true caller ID in
// P-Asserted-Identity, because carriers need it for emergency calls,
// billing and traces.
//
//   - req: the INVITE with its From header.
//   - trunk: the INVITE goes to a trunk.
func hideCaller(req *sip.Request, trunk bool) {
	fh := req.From()
	if fh == nil {
		return
	}
	if trunk && fh.Address.User != "anonymous" {
		pai := sip.Uri{Scheme: fh.Address.Scheme, User: fh.Address.User, Host: fh.Address.Host}
		req.AppendHeader(sip.NewHeader("P-Asserted-Identity", "<"+pai.String()+">"))
	}
	fh.DisplayName, fh.Address = "Anonymous", anonymousURI
	req.AppendHeader(sip.NewHeader("Privacy", "id"))
}

// displayName returns a caller name that can go in the quotes of a
// From header: no quotes, backslashes or control characters, and at
// most 64 characters.
//
//   - name: the caller name; it can be empty.
func displayName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > 64 {
		name = strings.TrimSpace(string(r[:64]))
	}
	return name
}

// fromOrAnonymous returns the caller ID user, or "anonymous" if it is
// empty.
func fromOrAnonymous(from string) string {
	if from == "" {
		return "anonymous"
	}
	return from
}

// newInvite builds an INVITE with From and To set.
//
//   - to: the request URI and the To address.
//   - from: the From address.
func (c *Channel) newInvite(to sip.Uri, from sip.Uri) *sip.Request {
	req := sip.NewRequest(sip.INVITE, to)
	// A Call-ID now, not when the client sends: the busy lamp of the
	// user names the call by it.
	id := sip.CallIDHeader(sip.GenerateTagN(32))
	req.AppendHeader(&id)
	fh := &sip.FromHeader{Address: from}
	fh.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(fh)
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: to.User, Host: to.Host}})
	return req
}

// invite sends the INVITE with an SDP offer, waits for the answer and
// starts the RTP session.
func (c *Channel) invite(ctx context.Context, ep *endpoint, req *sip.Request, t *trunk, opts module.DialOptions, latch, trusted bool, ref *referable) (*leg, error) {
	prefer := c.prefer
	if t != nil && t.prefer != nil {
		prefer = t.prefer
	}
	// A phone takes the bandwidth of its site; trunks are at the main
	// site. With a limit, the offer has only the admitted codec.
	var grant module.Grant
	if t == nil {
		var err error
		if grant, _, err = c.admitLeg(ref.by.User, req.Destination(), legFormats(opts, prefer, ptimeOf(opts))); err != nil {
			return nil, &module.DialError{Cause: causeNoCircuit, Text: err.Error()}
		}
		if f := grant.Format; f.Codec != media.CodecUnknown {
			opts.Formats, prefer = []media.Format{f}, []sdp.Codec{sdp.CodecOf(f.Codec)}
		}
	}
	started := false
	defer func() {
		if !started && grant.Release != nil {
			grant.Release()
		}
	}()
	codecs := offerCodecs(opts, prefer, c.comfortNoise())
	line := ""
	if t == nil {
		line = ref.by.User // the called phone
	}
	qm := c.marks(t, line)
	sess, err := c.openRTP(ep.bind, rtp.SessionConfig{Latch: latch, DSCP: qm.audio})
	if err != nil {
		return nil, &module.DialError{Cause: 47, Text: err.Error()}
	}
	ptime := ptimeOf(opts)
	local := ep.offerAddr()
	offer := &sdp.Session{
		Origin: "dpbx", ID: uint64(time.Now().Unix()), Addr: netip.AddrPortFrom(local, sess.LocalAddr().Port()),
		Codecs: codecs, Ptime: ptime, SendRecv: "sendrecv",
		Crypto: offerSRTP(c.srtpMode(t)),
	}
	if len(offer.Crypto) > 0 {
		offer.Proto = sdp.SAVP
	}
	video := c.offerVideo(opts, offer, ep, latch, c.srtpMode(t), qm.video)
	text := c.offerText(opts, offer, ep, latch, c.srtpMode(t), qm.audio)
	var iceCreds ice.Credentials
	if ep.webRTC() {
		// A browser needs DTLS-SRTP and ICE, whatever the SRTP setting.
		if iceCreds, err = setWebRTCOffer(offer); err != nil {
			sess.Close()
			closeRTP(video, text)
			return nil, &module.DialError{Cause: 47, Text: err.Error()}
		}
	}
	body, ctype := offer.Marshal(), "application/sdp"
	if t != nil && opts.Caller.Context == guard.ContextEmergency && opts.Caller.Location != nil {
		body, ctype = c.withLocation(req, t, body, opts)
	}
	req.SetBody(body)
	req.AppendHeader(sip.NewHeader("Content-Type", ctype))

	dlg, err := ep.dialogs.WriteInvite(ctx, req)
	if err != nil {
		sess.Close()
		closeRTP(video, text)
		return nil, hopFailed(t, &module.DialError{Cause: 38, Text: err.Error()})
	}
	if id := dlg.InviteRequest.CallID(); id != nil {
		c.tapRTP(sess, id.Value())
		c.tapRTP(video, id.Value())
		c.tapRTP(text, id.Value())
	}
	var (
		auth  sipgo.AnswerOptions
		early *sip.Response // a 18x that offers call completion on no reply
	)
	if t != nil {
		d := t.digest()
		auth = sipgo.AnswerOptions{Username: d.Username, Password: d.Password, OnResponse: func(res *sip.Response) error {
			if res.IsProvisional() && res.GetHeader("Call-Info") != nil {
				early = res
			}
			return nil
		}}
	}
	if err := dlg.WaitAnswer(ctx, auth); err != nil {
		sess.Close()
		closeRTP(video, text)
		dlg.Close()
		if resErr, ok := errors.AsType[*sipgo.ErrDialogResponse](err); ok {
			code := resErr.Res.StatusCode
			de := &module.DialError{Cause: q850Cause(code), Text: resErr.Error(), Declined: code == 603 && t == nil,
				Completion: c.completion(ep, t, req, resErr.Res, opts)}
			if code == 503 {
				return nil, hopFailed(t, de) // the server is out of service (RFC 3263, section 4.3)
			}
			return nil, de
		}
		if cc := c.completion(ep, t, req, early, opts); cc != nil && ctx.Err() != nil {
			// The ring time ended: the 18x offered call completion
			// on no reply.
			return nil, &module.DialError{Cause: 19, Text: err.Error(), Completion: cc}
		}
		if unreachable(err) {
			return nil, hopFailed(t, err)
		}
		return nil, err
	}
	if err := dlg.Ack(ctx); err != nil {
		c.log.Debug("sip: ACK", "err", err)
	}

	answerBody, _ := messageBody(dlg.InviteResponse)
	answer, err := sdp.Parse(answerBody)
	if err == nil && len(answer.Codecs) == 0 {
		err = sdp.ErrNoAudio
	}
	if err != nil {
		sess.Close()
		closeRTP(video, text)
		dlg.Bye(context.WithoutCancel(ctx))
		return nil, &module.DialError{Cause: 79, Text: "answer SDP: " + err.Error()}
	}
	crypto, ciph, err := answeredSRTP(offer.Crypto, answer)
	var agent *ice.Agent
	var remoteFP string
	if err == nil && ep.webRTC() {
		agent, remoteFP, err = startWebRTC(sess, iceCreds, answer)
	}
	if err != nil {
		sess.Close()
		closeRTP(video, text)
		dlg.Bye(context.WithoutCancel(ctx))
		return nil, &module.DialError{Cause: 88, Text: "answer SDP: " + err.Error()}
	}
	if ciph != nil {
		sess.SetCipher(ciph)
	}
	format := answer.Codecs[0].Format(ptime)
	if answer.Ptime > 0 {
		format.Ptime = answer.Ptime
	}
	sess.Configure(format, answer.Codecs[0].PT, ptOf(answer.Codecs, sdp.TelephoneEvent), ptOf(answer.Codecs, sdp.CN), remoteAddr(answer))

	l := &leg{ch: c, dlg: dlg, rtp: sess, narrow: codec.Narrow(sess, media.CodecPCMU), trunk: t, ref: ref, tariff: opts.Tariff, answer: time.Now(), release: grant.Release}
	started = true // end gives the bandwidth back
	if cont := dlg.InviteResponse.Contact(); cont != nil {
		ref.contact, ref.dest, ref.send = cont.Address, dlg.InviteResponse.Source(), dlg.Do
	}
	sent := *offer
	sent.Codecs = answer.Codecs // the codecs of the call, for an answer to a re-INVITE
	sent.Crypto = nil
	if remoteFP != "" {
		// An answer to a re-INVITE gives the role, not actpass.
		sent.Setup = "passive"
		if answer.Setup == "passive" {
			sent.Setup = "active"
		}
	}
	var remoteKey []byte
	if crypto != nil {
		sent.Crypto, remoteKey = []sdp.Crypto{*crypto}, usableCrypto(answer).Key
	}
	l.video, l.videoCodecs = answeredVideo(video, &sent, answer)
	l.answeredText(text, &sent, answer)
	l.stream = &stream{id: dlg.ID, peer: sourceAddr(dlg.InviteResponse.Source()), rtp: sess, codec: answer.Codecs[0], local: &sent, ref: ref, ep: ep, remoteKey: remoteKey, ice: agent, remoteFP: remoteFP, video: l.video, text: l.rtt.sock,
		t38: c.t38Requests(), dialog: dialogFns{do: dlg.Do, write: dlg.WriteRequest}}
	if cont := dlg.InviteResponse.Contact(); cont != nil {
		l.stream.dialog.target = cont.Address
	}
	c.addStream(l.stream)
	// When the far end sends BYE, close the socket: the bridge sees
	// media.ErrClosed and stops.
	l.stop = context.AfterFunc(dlg.Context(), func() { l.end() })
	return l, nil
}

// ptimeOf returns the packet time of the first format of opts; 20 ms
// if it has none.
func ptimeOf(opts module.DialOptions) time.Duration {
	if len(opts.Formats) > 0 && opts.Formats[0].Ptime > 0 {
		return opts.Formats[0].Ptime
	}
	return 20 * time.Millisecond
}

// offerCodecs returns the codecs to offer.
//
// A voice leg offers the formats of opts that are also in prefer, in
// the order of opts, so that two phones with the same codec need no
// conversion. The G.711 codecs of prefer follow, because D-PBX can
// convert any codec to G.711. With no formats in opts, the leg offers
// prefer. A data leg offers only G.711 and CLEARMODE.
//
// telephone-event follows, then comfort noise for a voice leg if cn is
// true.
func offerCodecs(opts module.DialOptions, prefer []sdp.Codec, cn bool) []sdp.Codec {
	if opts.Mode == media.ModeData {
		prefer = dataCodecs(prefer)
	}
	var out []sdp.Codec
	add := func(c sdp.Codec) {
		if !slices.ContainsFunc(out, func(o sdp.Codec) bool { return o.MediaCodec() == c.MediaCodec() }) {
			out = append(out, c)
		}
	}
	for _, f := range opts.Formats {
		if slices.ContainsFunc(prefer, func(p sdp.Codec) bool { return p.MediaCodec() == f.Codec }) ||
			(f.Codec.IsG711() || f.Codec == media.CodecClearmode) && opts.Mode == media.ModeData {
			add(sdp.CodecOf(f.Codec))
		}
	}
	switch {
	case len(out) == 0:
		for _, p := range prefer {
			add(p)
		}
		if opts.Mode == media.ModeData {
			out = append([]sdp.Codec{sdp.Clearmode}, out...)
		}
	case opts.Mode == media.ModeVoice:
		for _, p := range prefer {
			if p.MediaCodec().IsG711() {
				add(p)
			}
		}
	}
	out = append(out, sdp.TelephoneEvent)
	if cn && opts.Mode == media.ModeVoice {
		out = append(out, sdp.CN)
	}
	return out
}

// leg is an outgoing SIP call. It implements module.Leg.
type leg struct {
	ch     *Channel
	dlg    *sipgo.DialogClientSession
	rtp    *rtp.Session
	narrow media.Endpoint // the G.711 view of rtp
	trunk  *trunk         // nil for a call to a registered user
	tariff *module.Tariff // the price of a trunk call; nil if not known
	answer time.Time      // when the far end answered
	stream *stream        // for a re-INVITE from the far end
	stop   func() bool
	once   sync.Once
	ref    *referable
	// Video (video.go): the socket and the codecs; nil without video.
	video       *rtp.Session
	videoCodecs []sdp.VideoCodec
	rtt         rttMedia // the text stream (rtt.go); zero without text
	// The user and Call-ID of a call to a local user, for the busy
	// lamps; empty for a trunk.
	// mu guards blfUser, blfID, sca and ended: Dial sets them after
	// the call starts, and end can run at the same time.
	mu             sync.Mutex
	ended          bool // end ran
	blfUser, blfID string
	sca            scaRef // the appearance of a call to a shared line; zero for none
	release        func() // gives the bandwidth of the site back; nil for none
}

// Transfers returns the transfer requests of the phone
// (module.Transferable). A trunk leg never sends one.
func (l *leg) Transfers() <-chan module.Transfer { return l.ref.xfers }

// Transferrer returns the user of the phone.
func (l *leg) Transferrer() guard.Caller { return l.ref.by }

// Ended closes when the dialog ends.
func (l *leg) Ended() <-chan struct{} { return l.dlg.Context().Done() }

// ID returns the SIP Call-ID.
func (l *leg) ID() string { return l.dlg.InviteRequest.CallID().Value() }

// Media returns the audio of the leg as G.711.
func (l *leg) Media() media.Endpoint { return l.narrow }

// StopComfortNoise stops the comfort noise packets of the leg
// (module.NoiseStopper), for a modem on a voice call.
func (l *leg) StopComfortNoise() { l.rtp.SetComfortNoise(false) }

// NativeMedia returns the RTP session in the codec of the leg
// (module.NativeMedia).
func (l *leg) NativeMedia() media.Endpoint { return l.rtp }

// Hangup sends BYE, if the far end did not, and releases the leg.
func (l *leg) Hangup(ctx context.Context, _ int) error {
	var err error
	if l.dlg.Context().Err() == nil {
		err = l.dlg.Bye(ctx)
	}
	l.stop()
	l.end()
	return err
}

// whileOpen runs f with the lock of the leg if the leg has not ended,
// so that end sees what f sets. It returns false if the leg ended.
func (l *leg) whileOpen(f func()) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended {
		return false
	}
	f()
	return true
}

// end closes the RTP socket and gives the trunk call back. It runs
// once.
func (l *leg) end() {
	l.once.Do(func() {
		l.ch.log.Info("sip: rtp", "id", l.ID(), "stats", l.rtp.Report())
		l.ch.removeStream(l.stream)
		l.rtp.Close()
		closeRTP(l.video)
		l.rtt.close()
		l.dlg.Close()
		if l.trunk != nil {
			var cost int64
			if l.tariff != nil {
				cost = l.tariff.Cost(time.Since(l.answer))
			}
			l.trunk.limits.Finish(cost)
		}
		l.mu.Lock()
		l.ended = true
		blfUser, blfID, sca := l.blfUser, l.blfID, l.sca
		l.mu.Unlock()
		if blfUser != "" {
			l.ch.setDialog(blfUser, blfID, dialogState{direction: dirRecipient, state: dlgTerminated})
		}
		l.ch.setAppearance(sca, scaIdle, "", "")
		if l.release != nil {
			l.release()
		}
	})
}

// q850Cause maps a SIP final response to a Q.850 cause code (RFC 3398
// section 7.2.4.1).
func q850Cause(code int) int {
	switch code {
	case 404, 485, 604:
		return 1
	case 486, 600:
		return 17
	case 408:
		return 18
	case 480:
		return 20
	case 403, 603:
		return 21
	case 410:
		return 22
	case 484:
		return 28
	case 488, 606:
		return 65
	case 500, 503:
		return 41
	}
	return 31 // normal, unspecified
}

var (
	_ module.Transferable = (*leg)(nil)
	_ module.Transferable = (*call)(nil)
)

// MediaQuality returns the quality of the RTP that the far end sent
// (module.MediaReporter).
func (l *leg) MediaQuality() module.MediaQuality { return rtpQuality(l.rtp) }

// rtpQuality returns the receive statistics of an RTP session as a
// media quality, with the MOS estimate of its codec. It is safe after
// the session closes.
//
//   - s: the session; nil gives the zero value.
func rtpQuality(s *rtp.Session) module.MediaQuality {
	if s == nil {
		return module.MediaQuality{}
	}
	r := s.Report()
	return module.MediaQuality{Received: r.Received, Lost: r.Lost, Jitter: r.Jitter, MOS: r.MOS(s.Format().Codec)}
}

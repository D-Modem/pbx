package h323

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/h323"
	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/per"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/service/guard"
)

// The events of an outgoing call, for dial.
const (
	evProceeding = iota
	evAlerting
	evConnect
	evRelease
)

// event is a change of an outgoing call.
type event struct {
	kind  int
	cause int // the Q.850 cause of evRelease
}

// call is one H.323 call on its call signal connection. One
// connection has one call.
type call struct {
	c        *Channel
	ep       *EndpointConfig
	conn     net.Conn
	outgoing bool // D-PBX made the call
	log      *slog.Logger
	id       string
	crv      uint16
	callID   []byte
	confID   []byte

	wmu  sync.Mutex // orders the writes on conn
	sess *rtp.Session
	// local is the RTP address of D-PBX for the endpoint.
	local netip.AddrPort
	ctl   *control

	// tunnel tells that the endpoint takes H.245 in the call signals.
	tunnel atomic.Bool
	// fastStart is the answer to the Fast Start proposals of an
	// incoming call; nil if none. answered tells that a message took
	// it.
	fastStart [][]byte
	fsSent    atomic.Bool
	// fastOK tells that Fast Start set up the audio.
	fastOK atomic.Bool

	events chan event // the changes of an outgoing call
	done   chan struct{}
	once   sync.Once
}

// newCall makes a call on a connection.
//
//   - c: the channel.
//   - ep: the endpoint.
//   - conn: the call signal connection.
//   - outgoing: true when D-PBX makes the call.
func newCall(c *Channel, ep *EndpointConfig, conn net.Conn, outgoing bool) *call {
	crv := uint16(c.crv.Add(1)&0x7fff) | 1
	k := &call{c: c, ep: ep, conn: conn, outgoing: outgoing, crv: crv,
		id:     fmt.Sprintf("h323-%s-%d", ep.User, crv),
		events: make(chan event, 8), done: make(chan struct{}), callID: guid()}
	k.log = c.log.With("call", k.id)
	k.ctl = newControl(k)
	c.track(k, true)
	return k
}

// guid makes a globally unique ID.
func guid() []byte {
	b := make([]byte, 16)
	rand.Read(b)
	return b
}

// ID returns the ID of the call (module.Leg).
func (k *call) ID() string { return k.id }

// Media returns the audio of the call (module.Leg).
func (k *call) Media() media.Endpoint { return k.sess }

// Ended is closed when the call ends.
func (k *call) Ended() <-chan struct{} { return k.done }

// Hangup ends the call from D-PBX (module.Leg).
//
//   - cause: the Q.850 cause.
func (k *call) Hangup(_ context.Context, cause int) error {
	k.end(cause)
	return nil
}

// end ends the call once: it sends ReleaseComplete and closes the
// connection and the audio.
//
//   - cause: the Q.850 cause; 0 when the endpoint ended the call.
func (k *call) end(cause int) {
	k.once.Do(func() {
		if cause != 0 {
			k.ctl.endSession()
			k.send(q931.MsgReleaseComplete, h323.Body{ReleaseComplete: &h323.ReleaseComplete{
				ProtocolIdentifier: h323.ProtocolID, Reason: reasonOf(cause),
				CallIdentifier: h323.CallIdentifier{GUID: k.callID}}}, causeIE(cause))
		}
		close(k.done)
		k.conn.Close()
		k.ctl.close()
		if k.sess != nil {
			k.sess.Close()
		}
		k.c.track(k, false)
	})
}

// causeIE makes the Q.931 cause element.
//
//   - cause: the Q.850 cause.
func causeIE(cause int) q931.IE {
	return q931.IE{ID: q931.IECause, Data: q931.Cause{Value: uint8(cause)}.Append(nil)}
}

// reasonOf gives the ReleaseCompleteReason of a Q.850 cause, or nil
// for a normal end (H.225.0 table 5).
//
//   - cause: the Q.850 cause.
func reasonOf(cause int) *int {
	r := -1
	switch cause {
	case 16:
	case 17:
		r = h323.ReasonInConf
	case 1, 3:
		r = h323.ReasonUnreachableDestination
	case 20:
		r = h323.ReasonCalledPartyNotRegistered
	case 21:
		r = h323.ReasonDestinationRejection
	case 34:
		r = h323.ReasonNoBandwidth
	case 28:
		r = h323.ReasonBadFormatAddress
	default:
		r = h323.ReasonUndefined
	}
	if r < 0 {
		return nil
	}
	return &r
}

// causeOf gives the Q.850 cause of a ReleaseComplete: from the cause
// element, else from the reason.
//
//   - s: the message.
func causeOf(s *h323.Signal) int {
	if b := s.Q931.Get(q931.IECause); b != nil {
		if c, err := q931.ParseCause(b); err == nil && c.Value != 0 {
			return int(c.Value)
		}
	}
	rc := s.UI.PDU.Body.ReleaseComplete
	if rc == nil || rc.Reason == nil {
		return 16
	}
	switch *rc.Reason {
	case h323.ReasonInConf:
		return 17
	case h323.ReasonUnreachableDestination:
		return 3
	case h323.ReasonCalledPartyNotRegistered:
		return 20
	case h323.ReasonDestinationRejection:
		return 21
	case h323.ReasonNoBandwidth:
		return 34
	case h323.ReasonBadFormatAddress:
		return 28
	case h323.ReasonAdaptiveBusy:
		return 41
	case h323.ReasonNoPermission:
		return 21
	}
	return 31
}

// endpointType is the EndpointType of D-PBX: a gateway.
func (k *call) endpointType() h323.EndpointType {
	return h323.EndpointType{Vendor: &h323.VendorIdentifier{
		Vendor:    h323.H221NonStandard{T35CountryCode: 181, ManufacturerCode: 0x4450}, // 181: United States
		ProductID: []byte("D-PBX"), VersionID: []byte("1")},
		Gateway: &h323.GatewayInfo{Protocol: []h323.SupportedProtocols{{H323: &h323.Caps{}}}}}
}

// send writes one call signal message.
//
//   - t: the Q.931 message type.
//   - body: the H.225.0 message.
//   - ies: Q.931 elements before the user-user element.
func (k *call) send(t q931.Type, body h323.Body, ies ...q931.IE) error {
	return k.sendPDU(t, h323.UUPDU{Body: body}, ies...)
}

// sendPDU writes one call signal message with a complete
// H323-UU-PDU. It adds the H.245 tunnelling flag.
//
//   - t: the Q.931 message type.
//   - pdu: the H323-UU-PDU.
//   - ies: Q.931 elements before the user-user element.
func (k *call) sendPDU(t q931.Type, pdu h323.UUPDU, ies ...q931.IE) error {
	pdu.H245Tunnelling = true
	s := h323.Signal{Q931: q931.Message{CR: k.crv, FromDst: !k.outgoing, Type: t, IEs: ies}, UI: h323.UserInformation{PDU: pdu}}
	b, err := s.Marshal()
	if err != nil {
		k.log.Warn("h323: encode", "type", t, "err", err)
		return err
	}
	pkt, err := h323.AppendTPKT(nil, b)
	if err != nil {
		return err
	}
	k.wmu.Lock()
	defer k.wmu.Unlock()
	k.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err = k.conn.Write(pkt)
	return err
}

// read reads call signal messages until the connection ends, and
// gives each one to handle.
//
//   - first: handles the first message; it returns false to stop.
func (k *call) read(first func(*h323.Signal) bool) {
	defer k.end(16)
	r := bufio.NewReader(k.conn)
	for n := 0; ; n++ {
		b, err := h323.ReadTPKT(r)
		if err != nil {
			k.log.Debug("h323: connection ended", "err", err)
			if k.outgoing {
				k.notify(event{kind: evRelease, cause: 41})
			}
			return
		}
		s, err := h323.ParseSignal(b)
		if err != nil {
			k.log.Warn("h323: bad message", "err", err)
			continue
		}
		k.tunnel.Store(s.UI.PDU.H245Tunnelling)
		if n == 0 && first != nil && !first(s) {
			return
		}
		if n > 0 || first == nil {
			if !k.handle(s) {
				return
			}
		}
		// H.245 in the call signals.
		for _, m := range s.UI.PDU.H245Control {
			k.ctl.receive(m)
		}
	}
}

// handle takes one call signal message after the first. It returns
// false when the call ended.
//
//   - s: the message.
func (k *call) handle(s *h323.Signal) bool {
	body := s.UI.PDU.Body
	switch {
	case body.ReleaseComplete != nil:
		cause := causeOf(s)
		k.log.Debug("h323: release complete", "cause", cause)
		k.notify(event{kind: evRelease, cause: cause})
		k.end(0)
		return false
	case body.CallProceeding != nil:
		k.answerFast(body.CallProceeding.FastStart)
		k.ctl.connectTo(body.CallProceeding.H245Address)
		k.notify(event{kind: evProceeding})
	case body.Alerting != nil:
		k.answerFast(body.Alerting.FastStart)
		k.ctl.connectTo(body.Alerting.H245Address)
		k.notify(event{kind: evAlerting})
	case body.Progress != nil:
		k.answerFast(body.Progress.FastStart)
		k.ctl.connectTo(body.Progress.H245Address)
	case body.Connect != nil:
		k.answerFast(body.Connect.FastStart)
		k.ctl.connectTo(body.Connect.H245Address)
		k.notify(event{kind: evConnect})
	case body.Facility != nil:
		f := body.Facility
		k.answerFast(f.FastStart)
		k.ctl.connectTo(f.H245Address)
	}
	// Keys in Q.931 INFORMATION messages (the keypad element).
	if s.Q931.Type == q931.MsgInformation {
		for _, d := range s.Q931.Get(ieKeypad) {
			k.key(d)
		}
	}
	return true
}

// ieKeypad is the Q.931 keypad facility element.
const ieKeypad = 0x2c

// key gives a key of the endpoint to the reader of the audio.
//
//   - d: '0'-'9', '*', '#' or 'A'-'D'.
func (k *call) key(d byte) {
	if k.sess != nil {
		k.sess.InjectEvent(d)
	}
}

// notify gives an event to dial, without a wait.
//
//   - ev: the event.
func (k *call) notify(ev event) {
	if !k.outgoing {
		return
	}
	select {
	case k.events <- ev:
	default:
	}
}

// openMedia makes the RTP session on the address of D-PBX that the
// endpoint reaches.
//
//   - cd: the codec.
func (k *call) openMedia(cd codec) error {
	ip := k.conn.LocalAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
	s, err := rtp.Listen(netip.AddrPortFrom(ip, 0), rtp.SessionConfig{Format: cd.format, PT: cd.pt,
		Latch: true, DSCP: k.c.cfg.DSCP})
	if err != nil {
		return err
	}
	k.sess = s
	k.local = netip.AddrPortFrom(ip, s.LocalAddr().Port())
	return nil
}

// rtcp gives the RTCP address of D-PBX: the RTP port plus 1. D-PBX
// sends no RTCP; H.245 needs the address.
func (k *call) rtcp() netip.AddrPort {
	return netip.AddrPortFrom(k.local.Addr(), k.local.Port()+1)
}

// serve runs an incoming call: the endpoint sent the connection.
//
//   - ctx: the context of Receive.
func (k *call) serve(ctx context.Context) {
	k.read(func(s *h323.Signal) bool {
		setup := s.UI.PDU.Body.Setup
		if s.Q931.Type != q931.MsgSetup || setup == nil {
			k.log.Warn("h323: the first message is not a setup", "type", s.Q931.Type)
			return false
		}
		k.crv = s.Q931.CR
		k.callID, k.confID = setup.CallIdentifier.GUID, setup.ConferenceID
		if len(k.callID) != 16 {
			k.callID = guid()
		}
		dest := destOf(s)
		cd, ok := k.pickFast(h323.FastStart(setup.FastStart))
		if !ok {
			cd = k.c.prefer[0]
		}
		if err := k.openMedia(cd); err != nil {
			k.log.Warn("h323: media", "err", err)
			k.end(47)
			return false
		}
		if ok {
			k.fastStart = k.fastAnswer(h323.FastStart(setup.FastStart), cd)
		}
		k.ctl.codec = cd
		k.ctl.connectTo(setup.H245Address)
		k.send(q931.MsgCallProceeding, h323.Body{CallProceeding: &h323.CallProceeding{
			ProtocolIdentifier: h323.ProtocolID, DestinationInfo: k.endpointType(),
			CallIdentifier: h323.CallIdentifier{GUID: k.callID}}})
		k.log.Info("h323: incoming call", "dest", dest, "codec", cd.name, "fast_start", ok)
		go k.route(ctx, dest, cd)
		return true
	})
}

// destOf gives the called number of a setup: the first alias of the
// destination, else the called party number element.
//
//   - s: the setup message.
func destOf(s *h323.Signal) string {
	for _, a := range s.UI.PDU.Body.Setup.DestinationAddress {
		if d := a.String(); d != "" {
			return d
		}
	}
	if b := s.Q931.Get(q931.IECalled); b != nil {
		if n, err := q931.ParseNumber(b); err == nil {
			return n.Digits
		}
	}
	return ""
}

// route gives the incoming call to the dialplan.
//
//   - ctx: the context of Receive.
//   - dest: the called number.
//   - cd: the codec.
func (k *call) route(ctx context.Context, dest string, cd codec) {
	_, router := k.c.routerCtx()
	if router == nil {
		k.end(38)
		return
	}
	in := &inCall{call: k, format: cd.format, caller: guard.Caller{Authenticated: true, User: k.ep.User,
		Name: k.ep.Name, Context: k.ep.Context, Origin: guard.OriginPremises,
		Addr: k.ep.addr.Addr()}}
	// The dialplan stops when the endpoint ends the call.
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-k.done:
			cancel()
		case <-cctx.Done():
		}
	}()
	if err := router.Route(cctx, in, dest); err != nil {
		k.log.Info("h323: route", "dest", dest, "err", err)
		var de *module.DialError
		if errors.As(err, &de) {
			k.end(de.Cause)
			return
		}
	}
	k.end(16)
}

// inCall is an incoming call (module.Call).
type inCall struct {
	*call
	format media.Format
	caller guard.Caller
	ringMu sync.Mutex
	rang   bool
}

// Caller returns the user of the endpoint.
func (in *inCall) Caller() guard.Caller { return in.caller }

// Offered returns the format of the call.
func (in *inCall) Offered() []media.Format { return []media.Format{in.format} }

// SetMode sets the mode of the call: a data call has no comfort noise.
//
//   - m: the mode.
func (in *inCall) SetMode(m media.Mode) error {
	in.sess.SetComfortNoise(m != media.ModeData)
	return nil
}

// SetFormat accepts only the format of the call.
//
//   - f: the format.
func (in *inCall) SetFormat(f media.Format) error {
	if f.Codec != in.format.Codec {
		return fmt.Errorf("h323: the call uses %v", in.format.Codec)
	}
	return nil
}

// fastOnce gives the Fast Start answer for the first message that
// goes after the call proceeding, and nil after.
func (k *call) fastOnce() [][]byte {
	if k.fastStart == nil || !k.fsSent.CompareAndSwap(false, true) {
		return nil
	}
	k.fastOK.Store(true)
	return k.fastStart
}

// Ring sends Alerting (module.Call).
func (in *inCall) Ring(context.Context) error {
	in.ringMu.Lock()
	defer in.ringMu.Unlock()
	if in.rang {
		return nil
	}
	in.rang = true
	return in.send(q931.MsgAlerting, h323.Body{Alerting: &h323.Alerting{
		ProtocolIdentifier: h323.ProtocolID, DestinationInfo: in.endpointType(),
		CallIdentifier: h323.CallIdentifier{GUID: in.callID}, FastStart: in.fastOnce()}})
}

// Answer sends Connect (module.Call). Without Fast Start, D-PBX starts
// H.245 for the audio.
func (in *inCall) Answer(context.Context) error {
	select {
	case <-in.done:
		return media.ErrClosed
	default:
	}
	conn := &h323.Connect{ProtocolIdentifier: h323.ProtocolID, DestinationInfo: in.endpointType(),
		ConferenceID: in.confID, CallIdentifier: h323.CallIdentifier{GUID: in.callID}, FastStart: in.fastOnce()}
	if len(conn.ConferenceID) != 16 {
		conn.ConferenceID = guid()
	}
	if !in.fastOK.Load() && !in.tunnel.Load() {
		// The endpoint takes H.245 on a separate connection.
		if a, err := in.ctl.listen(); err == nil {
			conn.H245Address = h323.IPAddr(a)
		}
	}
	if err := in.send(q931.MsgConnect, h323.Body{Connect: conn}); err != nil {
		return err
	}
	in.ctl.start()
	return nil
}

// dial makes an outgoing call: it sends Setup and waits for Connect.
//
//   - ctx: ends the call attempt.
//   - lctx: the context of Receive.
//   - opts: the options of the leg.
func (k *call) dial(ctx, lctx context.Context, opts module.DialOptions) (module.Leg, error) {
	cds := k.offer(opts.Formats)
	if len(cds) == 0 {
		k.end(0)
		return nil, &module.DialError{Cause: 58, Text: "h323: no common codec"}
	}
	if err := k.openMedia(cds[0]); err != nil {
		k.end(0)
		return nil, &module.DialError{Cause: 47, Text: "h323: " + err.Error()}
	}
	k.ctl.codec = cds[0]
	k.callID, k.confID = guid(), guid()
	dest := k.ep.User
	from := opts.From
	if from == "" {
		from = opts.Caller.User
	}
	setup := &h323.Setup{ProtocolIdentifier: h323.ProtocolID, SourceInfo: k.endpointType(),
		DestinationAddress:    []h323.AliasAddress{h323.Digits(dest)},
		DestCallSignalAddress: h323.IPAddr(k.ep.addr), ConferenceID: k.confID,
		ConferenceGoal: h323.GoalCreate, CallIdentifier: h323.CallIdentifier{GUID: k.callID},
		SourceCallSignalAddress: h323.IPAddr(k.conn.LocalAddr().(*net.TCPAddr).AddrPort()),
		FastStart:               k.fastOffer(cds)}
	ies := []q931.IE{{ID: q931.IEBearer, Data: bearer(cds[0])}}
	if !opts.Hide && from != "" {
		setup.SourceAddress = []h323.AliasAddress{h323.Digits(from)}
		if name := opts.Caller.Name; name != "" {
			setup.SourceAddress = append(setup.SourceAddress, h323.AliasAddress{H323ID: &name})
			ies = append(ies, q931.IE{ID: q931.IEDisplay, Data: []byte(name)})
		}
		ies = append(ies, q931.IE{ID: q931.IECalling, Data: append([]byte{0x81}, ascii(from)...)})
	}
	ies = append(ies, q931.IE{ID: q931.IECalled, Data: append([]byte{0x81}, ascii(dest)...)})
	if err := k.send(q931.MsgSetup, h323.Body{Setup: setup}, ies...); err != nil {
		k.end(0)
		return nil, &module.DialError{Cause: 41, Text: "h323: " + err.Error()}
	}
	go k.read(nil)
	stop := context.AfterFunc(lctx, func() { k.end(16) })
	defer stop()
	for {
		select {
		case ev := <-k.events:
			switch ev.kind {
			case evConnect:
				if !k.fastOK.Load() {
					k.ctl.start()
				}
				return k, nil
			case evRelease:
				k.end(0)
				return nil, &module.DialError{Cause: ev.cause, Text: fmt.Sprintf("h323: release, cause %d", ev.cause),
					Declined: ev.cause == 21}
			}
		case <-ctx.Done():
			k.end(16)
			return nil, ctx.Err()
		case <-k.done:
			return nil, &module.DialError{Cause: 16, Text: "h323: the call ended"}
		}
	}
}

// ascii keeps the IA5 characters of s.
//
//   - s: the number.
func ascii(s string) []byte {
	var b []byte
	for _, r := range s {
		if r < 0x80 {
			b = append(b, byte(r))
		}
	}
	return b
}

// bearer gives the bearer capability element of a setup: speech, 64
// kbit/s, G.711.
//
//   - cd: the codec.
func bearer(cd codec) []byte {
	l1 := q931.Layer1ULaw
	if cd.name == "PCMA" {
		l1 = q931.Layer1ALaw
	}
	return []byte{0x80, 0x90, 0xa0 | l1}
}

// encode encodes a PER value, and logs an error.
//
//   - v: a pointer to the value.
func (k *call) encode(v any) []byte {
	b, err := per.Marshal(v)
	if err != nil {
		k.log.Warn("h323: encode", "err", err)
	}
	return b
}

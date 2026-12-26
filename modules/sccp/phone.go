package sccp

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/internal/station"
	"github.com/D-Modem/pbx/protocol/sccp"
	"github.com/D-Modem/pbx/service/guard"
)

// phone is one registered phone: its TCP session. The read loop of the
// session handles the messages about the buttons and the display; the
// station (package station) has the call logic. The phone gives the
// signals of the station as SCCP messages (station.Device).
type phone struct {
	c       *Channel
	dev     *DeviceConfig
	conn    net.Conn
	log     *slog.Logger
	version uint8 // the protocol version of the phone
	local   netip.Addr
	remote  netip.Addr
	st      *station.Station

	wmu sync.Mutex // serializes the writes
	w   *bufio.Writer
	buf []byte

	codec atomic.Pointer[codec] // the codec of the calls

	mu    sync.Mutex
	calls map[uint32]*pmedia // the audio of the calls, by call reference
}

// serve runs the session of one TCP connection: the registration, then
// the messages of the phone until the connection ends.
func (c *Channel) serve(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	ra, _ := netip.ParseAddrPort(conn.RemoteAddr().String())
	if !c.allowed(ra.Addr()) {
		c.log.Warn("sccp: connection from an address that is not allowed", "addr", ra)
		return
	}
	r := bufio.NewReader(conn)
	buf := make([]byte, sccp.HeaderSize+sccp.MaxData)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	m, err := sccp.Read(r, buf)
	if err != nil || m.ID != sccp.Register {
		return
	}
	reg, err := sccp.ParseRegister(m.Data)
	if err != nil {
		return
	}
	la, _ := netip.ParseAddrPort(conn.LocalAddr().String())
	p := &phone{c: c, conn: conn, version: reg.Version, local: la.Addr().Unmap(), remote: ra.Addr().Unmap(),
		w: bufio.NewWriter(conn), calls: map[uint32]*pmedia{}}
	p.codec.Store(&c.prefer[0])
	p.dev = c.devices[reg.Name]
	if p.dev == nil {
		c.log.Warn("sccp: unknown device", "name", reg.Name, "addr", ra)
		p.send(sccp.NewRegisterReject("Unknown device"))
		return
	}
	p.log = c.log.With("device", reg.Name)
	p.log.Info("sccp: registered", "addr", ra, "type", reg.Type, "version", reg.Version)
	p.st = station.New(c.stationConfig(p.dev, p.log, func() guard.Caller { return guard.Caller{Addr: p.remote} }), p)
	p.send(sccp.NewRegisterAck(c.keepAlive), sccp.NewEmpty(sccp.CapabilitiesReq))
	c.attach(p)
	defer c.detach(p)

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go p.st.Run(sctx)
	defer func() { cancel(); <-p.st.Done() }()
	for {
		conn.SetReadDeadline(time.Now().Add(3 * c.keepAlive))
		m, err := sccp.Read(r, buf)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				p.log.Info("sccp: session ended", "err", err)
			}
			return
		}
		if m.ID == sccp.Unregister {
			p.send(sccp.Message{ID: 0x0118, Data: make([]byte, 4)}) // UnregisterAck, status OK
			p.log.Info("sccp: unregistered")
			return
		}
		p.onPhone(m)
	}
}

// send writes messages to the phone.
func (p *phone) send(ms ...sccp.Message) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	for _, m := range ms {
		p.buf = m.Append(p.buf[:0])
		p.w.Write(p.buf)
	}
	p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := p.w.Flush(); err != nil {
		p.conn.Close()
	}
}

// onPhone handles one message from the phone. Its data is valid only
// in this call.
func (p *phone) onPhone(m sccp.Message) {
	switch m.ID {
	case sccp.KeepAlive:
		p.send(sccp.NewEmpty(sccp.KeepAliveAck))
	case sccp.CapabilitiesRes:
		p.chooseCodec(sccp.ParseCapabilities(m.Data))
	case sccp.ButtonTemplateReq:
		var bs []sccp.Button
		for i := range p.dev.Lines {
			bs = append(bs, sccp.Button{Instance: uint8(i + 1), Kind: sccp.StimLine})
		}
		for i := range p.dev.SpeedDials {
			bs = append(bs, sccp.Button{Instance: uint8(i + 1), Kind: sccp.StimSpeedDial})
		}
		p.send(sccp.NewButtonTemplate(bs))
	case sccp.LineStatReq:
		n := sccp.ParseUint(m.Data)
		if n >= 1 && int(n) <= len(p.dev.Lines) {
			l := p.dev.Lines[n-1]
			p.send(sccp.NewLineStat(n, l.User, labelOf(l)))
		}
	case sccp.SpeedDialStatReq:
		n := sccp.ParseUint(m.Data)
		if n >= 1 && int(n) <= len(p.dev.SpeedDials) {
			s := p.dev.SpeedDials[n-1]
			p.send(sccp.NewSpeedDialStat(n, s.Number, cmpOr(s.Label, s.Number)))
		}
	case sccp.ForwardStatReq:
		p.send(sccp.NewForwardStat(sccp.ParseUint(m.Data)))
	case sccp.TimeDateReq:
		p.send(sccp.NewDefineTimeDate(time.Now()))
	case sccp.SoftKeyTemplateReq:
		p.send(sccp.NewSoftKeyTemplate())
	case sccp.SoftKeySetReq:
		p.send(sccp.NewSoftKeySets(), sccp.NewSelectSoftKeys(sccp.Line{}, sccp.SetOnHook))
	case sccp.VersionReq:
		p.send(sccp.NewVersionRes("D-PBX"))
	case sccp.ServerReq:
		la, _ := netip.ParseAddrPort(p.conn.LocalAddr().String())
		p.send(sccp.NewServerRes("D-PBX", la))
	case sccp.RegisterAvailableLines:
		p.setMWI()
	case sccp.OffHook:
		p.st.OffHook(sccp.ParseHook(m.Data).Instance)
	case sccp.OnHook:
		p.st.OnHook()
	case sccp.KeypadButton:
		if d := sccp.Digit(sccp.ParseKey(m.Data).Code); d != 0 {
			p.st.Digit(d)
		}
	case sccp.SoftKeyEvent:
		p.onSoftKey(sccp.ParseKey(m.Data))
	case sccp.Stimulus:
		p.onStimulus(sccp.ParseKey(m.Data))
	case sccp.EnblocCall:
		p.st.DialNumber(0, sccp.ParseEnbloc(m.Data))
	case sccp.OpenReceiveChannelAck:
		a := sccp.ParseOpenAck(m.Data, p.version)
		p.mu.Lock()
		pm := p.calls[a.Ref]
		p.mu.Unlock()
		if pm != nil {
			pm.opened(a)
		}
	}
}

// onSoftKey handles a soft key.
func (p *phone) onSoftKey(k sccp.Key) {
	switch k.Code {
	case sccp.KeyNewCall:
		p.st.OffHook(k.Instance)
	case sccp.KeyAnswer:
		p.st.AnswerKey()
	case sccp.KeyEndCall:
		p.st.EndKey()
	case sccp.KeyDial:
		p.st.Send()
	case sccp.KeyBkspc:
		p.st.Backspace()
	case sccp.KeyRedial:
		p.st.Redial(k.Instance)
	}
}

// onStimulus handles a feature button: a line, a speed dial or redial.
func (p *phone) onStimulus(k sccp.Key) {
	switch k.Code {
	case sccp.StimLine:
		p.st.OffHook(k.Instance)
	case sccp.StimRedial:
		p.st.Redial(0)
	case sccp.StimSpeedDial:
		if k.Instance >= 1 && int(k.Instance) <= len(p.dev.SpeedDials) {
			p.st.DialNumber(0, p.dev.SpeedDials[k.Instance-1].Number)
		}
	}
}

// labelOf returns the label of a line.
func labelOf(l LineConfig) string { return cmpOr(l.Label, l.User) }

// cmpOr returns the first value that is not empty.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// chooseCodec takes the first codec of the configuration that the
// phone has. A phone that tells no known codec keeps the first codec.
func (p *phone) chooseCodec(caps []uint32) {
	for i, cd := range p.c.prefer {
		if slices.Contains(caps, cd.id) {
			p.codec.Store(&p.c.prefer[i])
			return
		}
	}
}

// setMWI sets the message lamp of the phone from the voicemail of its
// first line.
func (p *phone) setMWI() {
	mode := sccp.LampOff
	if p.c.waiting(p.dev.Lines[0].User) {
		mode = sccp.LampOn
	}
	p.send(sccp.NewSetLamp(sccp.StimVoicemail, 0, mode))
}

// ln returns the SCCP form of a line.
func ln(l station.Line) sccp.Line { return sccp.Line{Instance: l.Instance, Ref: l.Ref} }

// DialTone shows the phone off hook and plays the dial tone.
func (p *phone) DialTone(sl station.Line) {
	l := ln(sl)
	p.send(sccp.NewSetLamp(sccp.StimLine, l.Instance, sccp.LampOn),
		sccp.NewCallState(sccp.StateOffHook, l),
		sccp.NewActivateCallPlane(l.Instance),
		sccp.NewStartTone(sccp.ToneDial, l),
		sccp.NewSelectSoftKeys(l, sccp.SetOffHook))
}

// Digits stops the dial tone and shows the soft keys of the digits.
func (p *phone) Digits(sl station.Line) {
	l := ln(sl)
	p.send(sccp.NewStopTone(l), sccp.NewSelectSoftKeys(l, sccp.SetDigits))
}

// Proceed shows the dialled number of a call.
func (p *phone) Proceed(sl station.Line, from, to station.Party) {
	l := ln(sl)
	p.send(sccp.NewCallState(sccp.StateProceed, l),
		sccp.NewDialedNumber(to.Number, l),
		sccp.NewCallInfo(sccp.Party(from), sccp.Party(to), l, sccp.Outbound),
		sccp.NewSelectSoftKeys(l, sccp.SetRingOut))
}

// RingOut shows that the far end rings, with the ringback tone of the
// phone.
func (p *phone) RingOut(sl station.Line) {
	l := ln(sl)
	p.send(sccp.NewCallState(sccp.StateRingOut, l), sccp.NewStartTone(sccp.ToneAlert, l))
}

// Connected shows the call as connected.
func (p *phone) Connected(sl station.Line) {
	l := ln(sl)
	p.send(sccp.NewStopTone(l),
		sccp.NewActivateCallPlane(l.Instance),
		sccp.NewSelectSoftKeys(l, sccp.SetConnected),
		sccp.NewCallState(sccp.StateConnected, l))
}

// RingIn rings the phone with the caller ID.
func (p *phone) RingIn(sl station.Line, from, to station.Party) {
	l := ln(sl)
	p.send(sccp.NewCallState(sccp.StateRingIn, l),
		sccp.NewCallInfo(sccp.Party(from), sccp.Party(to), l, sccp.Inbound),
		sccp.NewSelectSoftKeys(l, sccp.SetRingIn),
		sccp.NewSetLamp(sccp.StimLine, l.Instance, sccp.LampBlink),
		sccp.NewSetRinger(sccp.RingInside),
		sccp.NewActivateCallPlane(l.Instance))
}

// Answered stops the ringer.
func (p *phone) Answered(sl station.Line) {
	l := ln(sl)
	p.send(sccp.NewSetRinger(sccp.RingOff),
		sccp.NewSetLamp(sccp.StimLine, l.Instance, sccp.LampOn),
		sccp.NewCallState(sccp.StateOffHook, l))
}

// Dead shows the end of a call while the phone is off hook.
func (p *phone) Dead(sl station.Line, t station.Tone) {
	l := ln(sl)
	p.send(sccp.NewSelectSoftKeys(l, sccp.SetConnected))
	switch t {
	case station.BusyTone:
		p.send(sccp.NewStartTone(sccp.ToneBusy, l))
	case station.ReorderTone:
		p.send(sccp.NewStartTone(sccp.ToneReorder, l))
	}
}

// Idle returns the phone to on hook.
func (p *phone) Idle(sl station.Line) {
	l := ln(sl)
	p.send(sccp.NewSetRinger(sccp.RingOff),
		sccp.NewStopTone(l),
		sccp.NewCallState(sccp.StateOnHook, l),
		sccp.NewClearPrompt(l),
		sccp.NewSetLamp(sccp.StimLine, l.Instance, sccp.LampOff),
		sccp.NewSelectSoftKeys(sccp.Line{}, sccp.SetOnHook),
		sccp.NewDefineTimeDate(time.Now()))
}

// dial rings a line of the phone and returns when the phone answers.
func (p *phone) dial(ctx context.Context, inst uint32, opts module.DialOptions) (module.Leg, error) {
	return p.st.Dial(ctx, inst, opts)
}

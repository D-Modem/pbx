package h323

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/D-Modem/pbx/protocol/h323"
	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/per"
)

// terminalType is the H.245 terminal type of D-PBX for the master and
// slave determination: a gateway (H.323 table 1).
const terminalType = 60

// The logical channel number of the audio from D-PBX.
const txChannel = 1

// control is the H.245 control of a call. It sends the messages in
// the call signals (tunnelling) or on a separate TCP connection. It
// opens one audio channel each way, with the codec of the call.
type control struct {
	k *call
	// codec is the codec of the call. The call sets it before the
	// control starts.
	codec  codec
	number int // the number for the master and slave determination

	mu      sync.Mutex
	conn    net.Conn     // the separate connection; nil if none
	ln      net.Listener // the listener for the separate connection
	started bool         // the capabilities and the determination were sent
	opened  bool         // the audio channel from D-PBX was opened
	msdDone bool         // D-PBX acked the determination of the endpoint
	closed  bool
}

// newControl makes the control of a call.
//
//   - k: the call.
func newControl(k *call) *control {
	var b [4]byte
	rand.Read(b[:])
	return &control{k: k, number: int(binary.BigEndian.Uint32(b[:]) & 0xffffff)}
}

// connectTo connects to the H.245 address of the endpoint, once.
//
//   - a: the address from a call signal; nil does nothing.
func (c *control) connectTo(a *h323.TransportAddress) {
	addr := a.AddrPort()
	if !addr.IsValid() {
		return
	}
	c.mu.Lock()
	if c.conn != nil || c.closed {
		c.mu.Unlock()
		return
	}
	// Mark the connection as taken while the dial runs.
	c.conn = &pending{}
	c.mu.Unlock()
	go func() {
		conn, err := net.DialTimeout("tcp", addr.String(), 5*time.Second)
		if err != nil {
			c.k.log.Warn("h323: H.245 connection", "addr", addr, "err", err)
			c.mu.Lock()
			c.conn = nil
			c.mu.Unlock()
			return
		}
		c.attach(conn)
	}()
}

// pending is a placeholder connection while a dial runs.
type pending struct{ net.Conn }

// listen opens a listener for the H.245 connection of the endpoint and
// gives its address.
func (c *control) listen() (netip.AddrPort, error) {
	ip := c.k.local.Addr()
	ln, err := net.Listen("tcp", netip.AddrPortFrom(ip, 0).String())
	if err != nil {
		return netip.AddrPort{}, err
	}
	c.mu.Lock()
	c.ln = ln
	c.mu.Unlock()
	go func() {
		defer ln.Close()
		ln.(*net.TCPListener).SetDeadline(time.Now().Add(30 * time.Second))
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		c.attach(conn)
	}()
	return netip.AddrPortFrom(ip, ln.Addr().(*net.TCPAddr).AddrPort().Port()), nil
}

// attach takes the separate H.245 connection, starts the control and
// reads the messages.
//
//   - conn: the connection.
func (c *control) attach(conn net.Conn) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		conn.Close()
		return
	}
	c.conn = conn
	c.started = false
	c.mu.Unlock()
	c.start()
	r := bufio.NewReader(conn)
	for {
		b, err := h323.ReadTPKT(r)
		if err != nil {
			return
		}
		c.receive(b)
	}
}

// close closes the separate connection and the listener.
func (c *control) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.conn != nil {
		if _, ok := c.conn.(*pending); !ok {
			c.conn.Close()
		}
	}
	if c.ln != nil {
		c.ln.Close()
	}
}

// send sends one H.245 message: on the separate connection, or else in
// a Facility message when the endpoint takes tunnelling. Without
// either, the message is dropped.
//
//   - m: the message.
func (c *control) send(m *h323.Control) {
	b, err := per.Marshal(m)
	if err != nil {
		c.k.log.Warn("h323: encode H.245", "err", err)
		return
	}
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if _, ok := conn.(*pending); conn != nil && !ok {
		pkt, err := h323.AppendTPKT(nil, b)
		if err == nil {
			conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			_, err = conn.Write(pkt)
		}
		if err != nil {
			c.k.log.Debug("h323: H.245 write", "err", err)
		}
		return
	}
	if !c.k.tunnel.Load() {
		return
	}
	c.k.sendPDU(q931.MsgFacility, h323.UUPDU{Body: h323.Body{Facility: &h323.Facility{
		ProtocolIdentifier: h323.ProtocolID, Reason: h323.FacilityUndefined,
		CallIdentifier: h323.CallIdentifier{GUID: c.k.callID}}}, H245Control: [][]byte{b}})
}

// usable tells if H.245 messages can go now.
func (c *control) usable() bool {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	_, wait := conn.(*pending)
	return (conn != nil && !wait) || c.k.tunnel.Load()
}

// start sends the capabilities of D-PBX and the master and slave
// determination, once.
func (c *control) start() {
	if !c.usable() {
		return
	}
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.mu.Unlock()
	c.send(&h323.Control{Request: &h323.Request{CapabilitySet: c.capabilities()}})
	c.send(&h323.Control{Request: &h323.Request{MasterSlave: &h323.MasterSlaveDetermination{
		TerminalType: terminalType, Number: c.number}}})
}

// capabilities makes the TerminalCapabilitySet of D-PBX: the codec of
// the call and keys (DTMF) in UserInputIndication.
func (c *control) capabilities() *h323.TerminalCapabilitySet {
	var empty []h323.MediaDistributionCapability
	mp := h323.MultipointCapability{MediaDistribution: empty}
	return &h323.TerminalCapabilitySet{SequenceNumber: 1, ProtocolIdentifier: h323.H245ProtocolID,
		MultiplexCapability: &h323.MultiplexCapability{H2250: &h323.H2250Capability{
			MaximumAudioDelayJitter: 60, ReceiveMultipoint: mp, TransmitMultipoint: mp, ReceiveTransmitMultipt: mp}},
		CapabilityTable: []h323.CapabilityTableEntry{
			{Number: 1, Capability: &h323.Capability{ReceiveAudio: audioCap(c.codec)}},
			{Number: 2, Capability: &h323.Capability{ReceiveUserInput: &h323.UserInputCapability{DTMF: &perNull}}},
			{Number: 3, Capability: &h323.Capability{ReceiveUserInput: &h323.UserInputCapability{Basic: &perNull}}},
		},
		CapabilityDescriptors: []h323.CapabilityDescriptor{{Number: 0, Simultaneous: [][]int{{1}, {2, 3}}}}}
}

// decision gives the result of the master and slave determination
// (H.245 C.2): true when D-PBX is the master. The second result is
// false when the numbers do not decide.
//
//   - m: the determination of the endpoint.
func (c *control) decision(m *h323.MasterSlaveDetermination) (bool, bool) {
	switch {
	case m.TerminalType < terminalType:
		return true, true
	case m.TerminalType > terminalType:
		return false, true
	}
	diff := (m.Number - c.number) & 0xffffff
	if diff == 0 || diff == 0x800000 {
		return false, false
	}
	return diff < 0x800000, true
}

// receive takes one H.245 message.
//
//   - b: the encoded message.
func (c *control) receive(b []byte) {
	var m h323.Control
	err := per.Unmarshal(b, &m)
	if err != nil && !errors.Is(err, per.ErrUnsupported) {
		c.k.log.Debug("h323: bad H.245 message", "err", err)
		return
	}
	// After ErrUnsupported, m has the part before the unknown type:
	// for a capability set, the sequence number and the first
	// capabilities.
	switch {
	case m.Request != nil:
		c.request(m.Request)
	case m.Response != nil:
		c.response(m.Response)
	case m.Command != nil && m.Command.EndSession != nil:
		c.k.log.Debug("h323: end session")
		c.k.end(16)
	case m.Indication != nil && m.Indication.UserInput != nil:
		ui := m.Indication.UserInput
		switch {
		case ui.Alphanumeric != nil:
			for i := range len(*ui.Alphanumeric) {
				c.k.key((*ui.Alphanumeric)[i])
			}
		case ui.Signal != nil && ui.Signal.SignalType != "":
			c.k.key(ui.Signal.SignalType[0])
		}
	}
}

// request answers an H.245 request.
//
//   - r: the request.
func (c *control) request(r *h323.Request) {
	switch {
	case r.CapabilitySet != nil:
		c.send(&h323.Control{Response: &h323.Response{CapabilitySetAck: &h323.SequenceNumber{Number: r.CapabilitySet.SequenceNumber}}})
		c.start()
		c.openAudio()
	case r.MasterSlave != nil:
		master, ok := c.decision(r.MasterSlave)
		if !ok {
			c.send(&h323.Control{Response: &h323.Response{MasterSlaveReject: &h323.MasterSlaveReject{}}})
			return
		}
		// The decision is the role of the endpoint.
		d := h323.DecisionMaster
		if master {
			d = h323.DecisionSlave
		}
		c.mu.Lock()
		c.msdDone = true
		c.mu.Unlock()
		c.send(&h323.Control{Response: &h323.Response{MasterSlaveAck: &h323.MasterSlaveAck{Decision: d}}})
	case r.OpenLogicalChannel != nil:
		c.openFrom(r.OpenLogicalChannel)
	case r.CloseLogicalChannel != nil:
		c.send(&h323.Control{Response: &h323.Response{CloseLogicalChannelAck: &h323.ChannelNumber{Channel: r.CloseLogicalChannel.Channel}}})
	case r.RequestChannelClose != nil:
		c.send(&h323.Control{Response: &h323.Response{RequestChannelCloseAck: &h323.ChannelNumber{Channel: r.RequestChannelClose.Channel}}})
	case r.RoundTripDelay != nil:
		c.send(&h323.Control{Response: &h323.Response{RoundTripDelay: &h323.SequenceNumber{Number: r.RoundTripDelay.Number}}})
	}
}

// response takes an H.245 response.
//
//   - r: the response.
func (c *control) response(r *h323.Response) {
	switch {
	case r.MasterSlaveAck != nil:
		// The ack tells the role of D-PBX. When the endpoint sent no
		// determination of its own, D-PBX confirms the role (H.245
		// C.2).
		c.mu.Lock()
		done := c.msdDone
		c.msdDone = true
		c.mu.Unlock()
		if done {
			return
		}
		d := h323.DecisionMaster
		if r.MasterSlaveAck.Decision == h323.DecisionMaster {
			d = h323.DecisionSlave
		}
		c.send(&h323.Control{Response: &h323.Response{MasterSlaveAck: &h323.MasterSlaveAck{Decision: d}}})
	case r.OpenLogicalChannelAck != nil:
		if fa := r.OpenLogicalChannelAck.ForwardAck; fa != nil && fa.H2250 != nil {
			if a := fa.H2250.MediaChannel.AddrPort(); a.IsValid() {
				c.k.sess.SetRemote(a)
			}
		}
		c.send(&h323.Control{Indication: &h323.Indication{OpenChannelConfirm: &h323.ChannelNumber{Channel: r.OpenLogicalChannelAck.Channel}}})
	case r.OpenLogicalChannelRej != nil:
		c.k.log.Warn("h323: the endpoint refused the audio", "codec", c.codec.name, "cause", r.OpenLogicalChannelRej.Cause)
	}
}

// openAudio opens the audio channel from D-PBX, once, when the audio
// has no Fast Start.
func (c *control) openAudio() {
	if c.k.fastOK.Load() {
		return
	}
	c.mu.Lock()
	if c.opened {
		c.mu.Unlock()
		return
	}
	c.opened = true
	c.mu.Unlock()
	c.send(&h323.Control{Request: &h323.Request{OpenLogicalChannel: &h323.OpenLogicalChannel{
		Channel: txChannel, Forward: h323.ForwardParameters{DataType: h323.DataType{Audio: audioCap(c.codec)},
			Multiplex: h323.MultiplexParameters{H2250: h2250(nil, h323.MediaAddr(c.k.rtcp()))}}}}})
}

// openFrom answers the request of the endpoint to open its audio
// channel to D-PBX. Only the codec of the call is accepted.
//
//   - olc: the request.
func (c *control) openFrom(olc *h323.OpenLogicalChannel) {
	cd, ok := codecOf(olc.Forward.DataType.Audio)
	if !ok || cd.name != c.codec.name {
		c.send(&h323.Control{Response: &h323.Response{OpenLogicalChannelRej: &h323.OpenLogicalChannelReject{
			Channel: olc.Channel, Cause: h323.RejectDataTypeNotSupported}}})
		return
	}
	sid := sessionAudio
	c.send(&h323.Control{Response: &h323.Response{OpenLogicalChannelAck: &h323.OpenLogicalChannelAck{
		Channel: olc.Channel, ForwardAck: &h323.ForwardAck{H2250: &h323.H2250AckParameters{SessionID: &sid,
			MediaChannel: h323.MediaAddr(c.k.local), MediaControlChannel: h323.MediaAddr(c.k.rtcp())}}}}})
}

// endSession sends EndSessionCommand when H.245 runs.
func (c *control) endSession() {
	c.mu.Lock()
	started := c.started
	c.mu.Unlock()
	if started {
		c.send(&h323.Control{Command: &h323.Command{EndSession: &h323.EndSession{Disconnect: &perNull}}})
	}
}

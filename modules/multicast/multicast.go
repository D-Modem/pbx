// Package multicast is channel.multicast: one-way pages to IP
// multicast groups. Many desk phones, SIP speakers and paging
// amplifiers listen to a multicast address and play what they get with
// no call set-up, so one page reaches any number of them.
//
// A target is "multicast:<group>". A dial "answers" at once; the leg
// sends the audio that it gets and never sends audio back. app.page
// with a multicast target thus pages the group, also together with
// SIP phones.
//
// Two formats are supported:
//
//   - rtp: plain RTP, G.711. Yealink, Grandstream, Cisco, Snom, Algo,
//     Axis, CyberData and most others.
//   - polycom: the Group Paging format of Polycom (Poly) phones
//     (Engineering Advisory 70568): alert packets, audio packets with
//     a redundant frame, and end packets.
package multicast

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.multicast"}

// Config is the "multicast" object: the groups by name.
type Config struct {
	Groups map[string]Group `json:"groups"`
}

// Group is one multicast group.
type Group struct {
	Addr   string `json:"addr"`   // the group and port, for example "239.1.1.1:5000"
	Format string `json:"format"` // "rtp" (default) or "polycom"
	// Codec is "pcmu" (default) or "pcma", for "rtp". "polycom" always
	// uses G.711 mu-law.
	Codec string `json:"codec"`
	// Channel is the Polycom paging channel, 26 to 50; default 26.
	// Polycom phones treat 49 as priority and 50 as emergency.
	Channel int    `json:"channel"`
	TTL     int    `json:"ttl"`       // the hops of the packets; default 1 (the local network)
	Iface   string `json:"interface"` // the network interface, for example "eth1"; default: the route of the system
	// CallerID is the text that Polycom phones show; default
	// "Page". At most 13 bytes.
	CallerID string `json:"caller_id"`
}

// group is a checked Group.
type group struct {
	Group
	name   string
	addr   netip.AddrPort
	format media.Format
	iface  *net.Interface // nil for the default
}

// Channel is the multicast channel driver.
type Channel struct {
	groups map[string]*group
	serial uint32       // the "host serial number" of the Polycom packets
	n      atomic.Int64 // the legs so far, for their IDs
	// unicast permits addresses that are not multicast; only for tests.
	unicast bool
}

// New checks the configuration and makes the channel.
func New(cfg Config) (*Channel, error) {
	return newChannel(cfg, false)
}

// newChannel is New; tests permit unicast addresses.
func newChannel(cfg Config, unicast bool) (*Channel, error) {
	c := &Channel{groups: map[string]*group{}, serial: rand.Uint32(), unicast: unicast}
	for name, g := range cfg.Groups {
		bad := func(format string, a ...any) error {
			return fmt.Errorf("multicast: group %q: "+format, append([]any{name}, a...)...)
		}
		if name == "" || strings.ContainsAny(name, "@:/ ") {
			return nil, fmt.Errorf("multicast: group name %q is empty or has @, :, / or a space", name)
		}
		addr, err := netip.ParseAddrPort(g.Addr)
		if err != nil {
			return nil, bad("addr %q is not an address and a port", g.Addr)
		}
		if !addr.Addr().IsMulticast() && !unicast {
			return nil, bad("%s is not a multicast address (224.0.0.0/4 or ff00::/8)", addr.Addr())
		}
		gr := &group{Group: g, name: name, addr: addr, format: media.G711u20}
		switch g.Format {
		case "", "rtp":
			gr.Format = "rtp"
			switch g.Codec {
			case "", "pcmu":
			case "pcma":
				gr.format = media.G711a20
			default:
				return nil, bad("codec %q is not pcmu or pcma", g.Codec)
			}
		case "polycom":
			if g.Channel == 0 {
				gr.Channel = 26
			}
			if gr.Channel < 26 || gr.Channel > 50 {
				return nil, bad("channel %d is not a paging channel, 26 to 50", g.Channel)
			}
			if len(g.CallerID) > callerIDLen {
				return nil, bad("caller_id has more than %d bytes", callerIDLen)
			}
		default:
			return nil, bad("format %q is not rtp or polycom", g.Format)
		}
		if g.TTL == 0 {
			gr.TTL = 1
		}
		if gr.TTL < 1 || gr.TTL > 255 {
			return nil, bad("ttl %d is not 1 to 255", g.TTL)
		}
		if g.Iface != "" {
			if gr.iface, err = net.InterfaceByName(g.Iface); err != nil {
				return nil, bad("interface %q: %v", g.Iface, err)
			}
		}
		c.groups[name] = gr
	}
	if len(c.groups) == 0 {
		return nil, errors.New("multicast: no groups")
	}
	return c, nil
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "multicast".
func (*Channel) Scheme() string { return "multicast" }

// Dial opens a page to a group. It returns when the group can get the
// audio; for "polycom", after the alert packets.
//
//   - target: "multicast:<group>".
func (c *Channel) Dial(ctx context.Context, target string, _ module.DialOptions) (module.Leg, error) {
	name := strings.TrimPrefix(target, "multicast:")
	g := c.groups[name]
	if g == nil {
		return nil, &module.DialError{Cause: 1, Text: fmt.Sprintf("multicast: no group %q", name)}
	}
	conn, err := g.open()
	if err != nil {
		return nil, &module.DialError{Cause: 38, Text: err.Error()}
	}
	l := &leg{id: fmt.Sprintf("multicast-%s-%d", name, c.n.Add(1)), conn: conn, to: net.UDPAddrFromAddrPort(g.addr),
		format: g.format, done: make(chan struct{})}
	if g.Format == "polycom" {
		l.send = newPolycom(g, c.serial)
	} else {
		l.send = newRTP(g)
	}
	if err := l.send.start(ctx, l.write); err != nil {
		conn.Close()
		return nil, &module.DialError{Cause: 38, Text: err.Error()}
	}
	return l, nil
}

// open opens the socket of a group, with the TTL and the interface.
func (g *group) open() (*net.UDPConn, error) {
	network := "udp4"
	if g.addr.Addr().Is6() {
		network = "udp6"
	}
	conn, err := net.ListenUDP(network, nil)
	if err != nil {
		return nil, err
	}
	if g.addr.Addr().IsMulticast() {
		if g.addr.Addr().Is6() {
			p := ipv6.NewPacketConn(conn)
			err = p.SetMulticastHopLimit(g.TTL)
			if err == nil && g.iface != nil {
				err = p.SetMulticastInterface(g.iface)
			}
		} else {
			p := ipv4.NewPacketConn(conn)
			err = p.SetMulticastTTL(g.TTL)
			if err == nil && g.iface != nil {
				err = p.SetMulticastInterface(g.iface)
			}
		}
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("multicast: group %s: %w", g.name, err)
	}
	return conn, nil
}

// sender makes the packets of one format.
type sender interface {
	// start sends the packets before the audio.
	start(ctx context.Context, write func([]byte) error) error
	// audio returns the packet of one frame of audio, in buf.
	audio(buf []byte, f *media.Frame) []byte
	// end sends the packets after the audio.
	end(write func([]byte) error)
}

// leg is one page to a group (module.Leg). Its media endpoint sends
// what it gets and never reads audio.
type leg struct {
	id     string
	conn   *net.UDPConn
	to     *net.UDPAddr
	format media.Format
	send   sender

	mu   sync.Mutex // one writer at a time; buf is the packet
	buf  []byte
	once sync.Once
	done chan struct{} // closes at the hangup
}

// ID returns the ID of the leg.
func (l *leg) ID() string { return l.id }

// Media returns the endpoint of the page.
func (l *leg) Media() media.Endpoint { return (*endpoint)(l) }

// Hangup sends the end packets and closes the socket.
func (l *leg) Hangup(context.Context, int) error {
	l.once.Do(func() {
		close(l.done)
		l.mu.Lock()
		defer l.mu.Unlock()
		l.send.end(l.write)
		l.conn.Close()
	})
	return nil
}

// write sends one packet to the group.
func (l *leg) write(b []byte) error {
	_, err := l.conn.WriteToUDP(b, l.to)
	return err
}

// endpoint is the media endpoint of a leg.
type endpoint leg

// Format returns the format of the group.
func (e *endpoint) Format() media.Format { return e.format }

// ReadFrame waits for the hangup: the group sends no audio back.
func (e *endpoint) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-e.done:
		return nil, media.ErrClosed
	}
}

// WriteFrame sends a frame of audio to the group. Telephone events
// and comfort noise do not go.
func (e *endpoint) WriteFrame(_ context.Context, f *media.Frame) error {
	defer f.Release()
	if f.Event || f.CN {
		return nil
	}
	select {
	case <-e.done:
		return media.ErrClosed
	default:
	}
	g711.ConvertFrame(f, e.format.Codec)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.buf = e.send.audio(e.buf[:0], f)
	if err := (*leg)(e).write(e.buf); err != nil && errors.Is(err, net.ErrClosed) {
		return media.ErrClosed
	}
	return nil // a lost packet does not stop the page
}

// rtpSender makes plain RTP packets.
type rtpSender struct {
	sent bool // a packet was sent: the next one has no marker bit
	pt   uint8
	ssrc uint32
	seq  uint16
	ts   uint32
}

// newRTP returns the RTP sender of a group.
func newRTP(g *group) *rtpSender {
	s := &rtpSender{ssrc: rand.Uint32(), seq: uint16(rand.Uint32()), ts: rand.Uint32()}
	if g.format.Codec == media.CodecPCMA {
		s.pt = 8
	}
	return s
}

func (*rtpSender) start(context.Context, func([]byte) error) error { return nil }
func (*rtpSender) end(func([]byte) error)                          {}

// audio returns the RTP packet of a frame. The first packet has the
// marker bit.
func (s *rtpSender) audio(buf []byte, f *media.Frame) []byte {
	p := rtp.Packet{Marker: !s.sent, PayloadType: s.pt, Seq: s.seq, Timestamp: s.ts, SSRC: s.ssrc, Payload: f.Payload}
	s.sent = true
	s.seq++
	s.ts += uint32(len(f.Payload))
	return p.Append(buf)
}

// The Polycom Group Paging format (Engineering Advisory 70568).
const (
	opAlert      = 0x0F // a page starts
	opTransmit   = 0x10 // audio
	opEnd        = 0xFF // the page ended
	callerIDLen  = 13   // the fixed length of the caller ID field
	alertPackets = 31   // the alert packets before the audio
	endPackets   = 12   // the end packets after the audio
	codecG711u   = 0x00 // the codec type of G.711 mu-law
)

// polycomGap is the time between two alert or end packets; the end
// packets start after endDelay. Tests make them short.
var (
	polycomGap = 30 * time.Millisecond
	endDelay   = 50 * time.Millisecond
)

// polycomSender makes Polycom Group Paging packets.
type polycomSender struct {
	header [7 + callerIDLen]byte // the header without the op code in byte 0
	prev   []byte                // the audio of the last packet, sent again as the redundant frame
	ts     uint32
}

// newPolycom returns the Polycom sender of a group.
//
//   - serial: the "host serial number"; one value for all pages of
//     D-PBX, unique among the senders on the channel.
func newPolycom(g *group, serial uint32) *polycomSender {
	s := &polycomSender{ts: rand.Uint32()}
	s.header[1] = byte(g.Channel)
	binary.BigEndian.PutUint32(s.header[2:6], serial)
	s.header[6] = callerIDLen
	id := g.CallerID
	if id == "" {
		id = "Page"
	}
	copy(s.header[7:], id) // the rest stays zero: the null end
	return s
}

// packet returns the header of an op code in buf.
func (s *polycomSender) packet(buf []byte, op byte) []byte {
	buf = append(buf, s.header[:]...)
	buf[len(buf)-len(s.header)] = op
	return buf
}

// repeat sends n packets of one op code, polycomGap apart.
func (s *polycomSender) repeat(ctx context.Context, write func([]byte) error, op byte, n int) error {
	b := s.packet(nil, op)
	for i := range n {
		if err := write(b); err != nil {
			return err
		}
		if i < n-1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(polycomGap):
			}
		}
	}
	return nil
}

// start sends the alert packets.
func (s *polycomSender) start(ctx context.Context, write func([]byte) error) error {
	return s.repeat(ctx, write, opAlert, alertPackets)
}

// end waits endDelay and sends the end packets.
func (s *polycomSender) end(write func([]byte) error) {
	time.Sleep(endDelay)
	_ = s.repeat(context.Background(), write, opEnd, endPackets)
}

// audio returns the transmit packet of a frame: the header, the audio
// header (codec, flags, the timestamp of the new frame), the frame of
// the last packet again, and the new frame. The first packet has no
// redundant frame.
func (s *polycomSender) audio(buf []byte, f *media.Frame) []byte {
	buf = s.packet(buf, opTransmit)
	buf = append(buf, codecG711u, 0)
	buf = binary.BigEndian.AppendUint32(buf, s.ts)
	buf = append(buf, s.prev...)
	buf = append(buf, f.Payload...)
	s.prev = append(s.prev[:0], f.Payload...)
	s.ts += uint32(len(f.Payload))
	return buf
}

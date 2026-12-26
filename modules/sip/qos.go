package sip

import (
	"fmt"
	"net"
	"net/netip"
	"syscall"

	"github.com/D-Modem/pbx/system/qos"
)

// DSCPConfig is the DSCP marking (RFC 2474) of the packets of the
// channel, of a trunk or of a line. A field that is not set takes the
// value of the level above: the line or the trunk, then the channel,
// then the default. 0 turns the marking off (best effort).
type DSCPConfig struct {
	SIP   *int `json:"sip"`   // SIP requests and responses; default 24 (CS3)
	Audio *int `json:"audio"` // RTP audio, also modem and fax calls; default 46 (EF)
	Video *int `json:"video"` // RTP video; default 34 (AF41)
}

// marks are the DSCP values of one trunk, line or the channel.
type marks struct{ sip, audio, video int }

// defaultMarks are the values of a channel with no "dscp" setting.
var defaultMarks = marks{sip: qos.CS3, audio: qos.EF, video: qos.AF41}

// over returns base with the fields that d sets.
func (d DSCPConfig) over(base marks) marks {
	for _, f := range []struct {
		v   *int
		out *int
	}{{d.SIP, &base.sip}, {d.Audio, &base.audio}, {d.Video, &base.video}} {
		if f.v != nil {
			*f.out = *f.v
		}
	}
	return base
}

// check returns an error if a value is not 0 to 63.
//
//   - name: the name of the setting, for the error.
func (d DSCPConfig) check(name string) error {
	for _, f := range []struct {
		key string
		v   *int
	}{{"sip", d.SIP}, {"audio", d.Audio}, {"video", d.Video}} {
		if f.v != nil {
			if err := qos.Check(name+" "+f.key, *f.v); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkDSCP checks the "dscp" settings of the channel and of the
// lines. The trunks check theirs in newTrunk.
func (c *Config) checkDSCP() error {
	if err := c.DSCP.check("dscp"); err != nil {
		return err
	}
	for user, d := range c.LineDSCP {
		if err := d.check(fmt.Sprintf("line_dscp %s", user)); err != nil {
			return err
		}
	}
	return nil
}

// marks returns the DSCP values of a call or a packet: those of the
// trunk, or of the line of a local user, over those of the channel.
//
//   - t: the trunk; nil for a phone.
//   - user: the user of the line; "" for none.
func (c *Channel) marks(t *trunk, user string) marks {
	m := c.cfg.DSCP.over(defaultMarks)
	switch {
	case t != nil:
		return t.cfg.DSCP.over(m)
	case user != "":
		if d, ok := c.cfg.LineDSCP[user]; ok {
			return d.over(m)
		}
	}
	return m
}

// sipMark returns the DSCP value of a SIP packet to an address: that
// of the trunk at the address, or of the line that registered from it,
// or of the channel.
//
//   - ap: the remote address.
func (c *Channel) sipMark(ap netip.AddrPort) int {
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	if p := c.trunks.Load(); p != nil {
		for _, t := range *p {
			if t.matches(ap) {
				return c.marks(t, "").sip
			}
		}
	}
	// Only the lines with their own value: a search of all bindings
	// for each packet costs too much.
	for user, d := range c.cfg.LineDSCP {
		if d.SIP == nil {
			continue
		}
		if b, ok := c.binding(user); ok && bindingAt(b, ap) {
			return *d.SIP
		}
	}
	return c.marks(nil, "").sip
}

// sipMarkOf is sipMark for a net.Addr or a "host:port" text. An
// address that is not an IP address gets the value of the channel.
func (c *Channel) sipMarkOf(addr any) int {
	var s string
	switch a := addr.(type) {
	case *net.UDPAddr:
		return c.sipMark(a.AddrPort())
	case net.Addr:
		s = a.String()
	case string:
		s = a
	}
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		return c.marks(nil, "").sip
	}
	return c.sipMark(ap)
}

// markedConn wraps the UDP socket of an endpoint: each SIP packet gets
// the DSCP value of its remote address.
func (c *Channel) markedConn(pc net.PacketConn) net.PacketConn {
	m, err := qos.NewPacketConn(pc, func(a net.Addr) int { return c.sipMarkOf(a) })
	if err != nil {
		c.log.Warn("sip: no DSCP marking on the SIP socket", "err", err)
		return pc
	}
	return m
}

// dialControl marks the TCP and TLS connections that D-PBX opens, for
// example to a TLS trunk.
func (c *Channel) dialControl() func(network, address string, rc syscall.RawConn) error {
	return qos.Control(func(addr string) int { return c.sipMarkOf(addr) })
}

// bindingAt tells if a binding registered from an address.
func bindingAt(b Binding, ap netip.AddrPort) bool {
	src, err := netip.ParseAddrPort(b.Source)
	return err == nil && netip.AddrPortFrom(src.Addr().Unmap(), src.Port()) == ap
}

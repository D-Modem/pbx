package sip

import (
	"io"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"
)

// dscp returns a pointer to a DSCP value, for the settings.
func dscp(v int) *int { return &v }

// qosChannel is a channel with a trunk at 192.0.2.0/24, a line 201
// with its own values, and a line 202 registered from 198.51.100.7.
func qosChannel(t *testing.T) *Channel {
	t.Helper()
	c := &Channel{log: slog.New(slog.NewTextHandler(io.Discard, nil)), reg: newRegistrar(nil)}
	c.cfg.DSCP = DSCPConfig{Video: dscp(0)}
	c.cfg.LineDSCP = map[string]DSCPConfig{"201": {Audio: dscp(34)}, "202": {SIP: dscp(16)}}
	tr, err := newTrunk("pstn", TrunkConfig{Host: "192.0.2.1", Match: []string{"192.0.2.0/24"}, DSCP: DSCPConfig{SIP: dscp(26), Audio: dscp(40)}}, dnsLocator)
	if err != nil {
		t.Fatal(err)
	}
	trunks := map[string]*trunk{"pstn": tr}
	c.trunks.Store(&trunks)
	c.reg.set("202", Binding{Contact: "sip:202@198.51.100.7:5062", Source: "198.51.100.7:5062"}, time.Hour)
	return c
}

// TestMarks checks the values of the channel, of a trunk and of a line.
func TestMarks(t *testing.T) {
	c := qosChannel(t)
	tr, _ := c.trunk("pstn")
	for name, tc := range map[string]struct {
		got, want marks
	}{
		"channel": {c.marks(nil, ""), marks{sip: 24, audio: 46, video: 0}},
		"trunk":   {c.marks(tr, "201"), marks{sip: 26, audio: 40, video: 0}},
		"line":    {c.marks(nil, "201"), marks{sip: 24, audio: 34, video: 0}},
		"other":   {c.marks(nil, "203"), marks{sip: 24, audio: 46, video: 0}},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, tc.got, tc.want)
		}
	}
}

// TestSIPMark checks the value of a SIP packet by its address.
func TestSIPMark(t *testing.T) {
	c := qosChannel(t)
	for addr, want := range map[string]int{
		"192.0.2.9:5060":          26, // the trunk
		"[::ffff:192.0.2.9]:5060": 26, // the trunk, as an IPv6 socket gives it
		"198.51.100.7:5062":       16, // line 202
		"198.51.100.7:5060":       24, // another port of that address
		"203.0.113.5:5060":        24,
		"sip.example.com:5060":    24, // not an IP address
	} {
		if got := c.sipMarkOf(addr); got != want {
			t.Errorf("%s: %d, want %d", addr, got, want)
		}
	}
	udp := net.UDPAddrFromAddrPort(netip.MustParseAddrPort("192.0.2.9:5060"))
	if got := c.sipMarkOf(udp); got != 26 {
		t.Errorf("UDP address: %d", got)
	}
}

// TestDSCPCheck checks that a value over 63 is refused.
func TestDSCPCheck(t *testing.T) {
	if err := (&Config{DSCP: DSCPConfig{Audio: dscp(46)}}).checkDSCP(); err != nil {
		t.Error(err)
	}
	if (&Config{DSCP: DSCPConfig{Audio: dscp(64)}}).checkDSCP() == nil {
		t.Error("audio 64 is accepted")
	}
	if (&Config{LineDSCP: map[string]DSCPConfig{"201": {SIP: dscp(-1)}}}).checkDSCP() == nil {
		t.Error("line sip -1 is accepted")
	}
	if _, err := newTrunk("x", TrunkConfig{Host: "192.0.2.1", DSCP: DSCPConfig{Video: dscp(99)}}, dnsLocator); err == nil {
		t.Error("trunk video 99 is accepted")
	}
}

// BenchmarkSIPMark is the cost of the mark of one SIP packet, with one
// trunk and two lines with their own values.
func BenchmarkSIPMark(b *testing.B) {
	c := qosChannel(&testing.T{})
	ap := netip.MustParseAddrPort("203.0.113.5:5060")
	for b.Loop() {
		c.sipMark(ap)
	}
}

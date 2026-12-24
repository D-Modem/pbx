package sip

import (
	"net"
	"net/netip"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// causeNoCircuit is the Q.850 cause of a leg that its site has no
// bandwidth for: no circuit available.
const causeNoCircuit = 34

// spareCodecs are the codecs that D-PBX can offer to a phone in place
// of the first codec of a leg, when the site of the phone has too
// little bandwidth (Config.Codecs of service/sites gives the order).
var spareCodecs = []sdp.Codec{sdp.GSM, sdp.Opus, sdp.G722, sdp.PCMU, sdp.PCMA}

// admitLeg takes the bandwidth of one leg to or from a phone at its
// site. It returns the zero Grant with no sites or no limit.
//
//   - user: the SIP user of the phone; empty if not known.
//   - source: the address of the phone, "host:port" or "host".
//   - offered: the formats that the leg can use, in order of preference.
func (c *Channel) admitLeg(user, source string, offered []media.Format) (module.Grant, string, error) {
	if c.sites == nil {
		return module.Grant{}, "", nil
	}
	site := c.sites.Site(user, addrOf(source))
	g, err := c.sites.Admit(site, offered)
	return g, site, err
}

// addrOf returns the IP address of "host:port" or "host"; the zero
// Addr if it is not an IP address.
func addrOf(source string) netip.Addr {
	if ap, err := netip.ParseAddrPort(source); err == nil {
		return ap.Addr()
	}
	host, _, err := net.SplitHostPort(source)
	if err != nil {
		host = source
	}
	a, _ := netip.ParseAddr(host)
	return a
}

// legFormats returns the formats that an outgoing leg can use, for
// admitLeg: the formats of opts (else the codecs of prefer), then the
// spare codecs. A data leg can use only G.711.
//
//   - opts: the options of the leg.
//   - prefer: the codecs of the channel or trunk.
//   - ptime: the packet time of the offer.
func legFormats(opts module.DialOptions, prefer []sdp.Codec, ptime time.Duration) []media.Format {
	out := opts.Formats
	if len(out) == 0 {
		for _, p := range prefer {
			out = append(out, p.Format(ptime))
		}
	}
	if opts.Mode == media.ModeData {
		var g711 []media.Format
		for _, f := range out {
			if f.Codec.IsG711() {
				g711 = append(g711, f)
			}
		}
		if len(g711) == 0 {
			g711 = []media.Format{media.G711u20}
		}
		return g711
	}
	out = append([]media.Format(nil), out...)
	for _, s := range spareCodecs {
		out = append(out, s.Format(ptime))
	}
	return out
}

// releaseGrant gives the bandwidth of an incoming call back.
func (c *call) releaseGrant() {
	c.mu.Lock()
	g := c.grant
	c.grant = module.Grant{}
	c.mu.Unlock()
	if g.Release != nil {
		g.Release()
	}
}

// grantForMode changes the grant of an incoming call for its media
// mode before the answer: a modem call needs G.711, not a smaller
// codec. c.mu is held. It returns false if the site has no bandwidth
// for G.711.
func (c *call) grantForMode() bool {
	f := c.grant.Format
	if c.mode != media.ModeData || f.Codec == media.CodecUnknown || f.Codec.IsG711() {
		return true
	}
	c.grant.Release()
	g, err := c.ch.sites.Admit(c.site, []media.Format{{Codec: media.CodecPCMU, Rate: 8000, Ptime: f.Ptime}})
	c.grant = g
	return err == nil
}

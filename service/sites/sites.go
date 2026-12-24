// Package sites is the call admission control of D-PBX. A site is a
// branch office: the subnets of its phones and the bandwidth of the WAN
// link between the site and D-PBX. Each call leg between D-PBX and a
// phone at a site takes the bandwidth of its codec from the budget of
// the site. When the budget is too small, the leg uses a smaller codec
// of the site, or D-PBX refuses it.
//
// The main site, where D-PBX is, has the name "" and no limit.
package sites

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// Config is one site in the "sites" object of the configuration.
type Config struct {
	// Subnets are the networks of the phones at the site, for example
	// "10.2.0.0/16". The longest subnet that has the address of a phone
	// gives its site.
	Subnets []string `json:"subnets"`
	// Users are the SIP users that are always at the site, whatever
	// their address, for example phones behind one NAT address.
	Users []string `json:"users"`
	// Kbps is the bandwidth for calls on the WAN link, in kbit/s, in one
	// direction. 0: no limit; D-PBX only counts the calls.
	Kbps int `json:"kbps"`
	// Codecs are the smaller codecs to try, in order, when the first
	// codec of a leg costs too much: "gsm", "opus", "pcmu", "pcma" or
	// "g722".
	Codecs []string `json:"codecs"`
	// OverLimit is the dial plan target for a call from the site when
	// the budget is too small, for example a recorded message. Empty:
	// D-PBX refuses the call with cause 34 (no circuit available).
	OverLimit string `json:"over_limit"`
}

// Usage is the state of one site.
type Usage struct {
	Name  string
	Kbps  int // the bandwidth that the legs use now, rounded up
	Limit int // the bandwidth of the site; 0 for no limit
	Legs  int // the legs that use the WAN link now
}

// ErrOverLimit tells that the site has no bandwidth for one more leg.
var ErrOverLimit = errors.New("sites: the bandwidth limit of the site is used")

// Set is all sites. It implements module.Admission. The zero Set and a
// nil *Set have no sites.
type Set struct {
	mu       sync.Mutex
	sites    map[string]*site
	byUser   map[string]string
	prefixes []prefixSite // the subnets, longest first
}

// site is one site and the bandwidth that its legs use.
type site struct {
	name   string
	cfg    Config
	codecs []media.Codec // Config.Codecs
	used   int           // bit/s
	legs   int
}

// prefixSite is one subnet of a site.
type prefixSite struct {
	prefix netip.Prefix
	site   string
}

// New makes the sites of the configuration.
//
//   - cfg: the sites by name. A name must not be empty.
func New(cfg map[string]Config) (*Set, error) {
	s := &Set{sites: make(map[string]*site), byUser: make(map[string]string)}
	for name, c := range cfg {
		if name == "" {
			return nil, errors.New("sites: a site has no name")
		}
		if c.Kbps < 0 {
			return nil, fmt.Errorf("sites: %s: kbps is negative", name)
		}
		st := &site{name: name, cfg: c}
		for _, n := range c.Codecs {
			mc, ok := codecNames[strings.ToLower(n)]
			if !ok {
				return nil, fmt.Errorf("sites: %s: unknown codec %q", name, n)
			}
			st.codecs = append(st.codecs, mc)
		}
		for _, sn := range c.Subnets {
			p, err := netip.ParsePrefix(sn)
			if err != nil {
				return nil, fmt.Errorf("sites: %s: %w", name, err)
			}
			s.prefixes = append(s.prefixes, prefixSite{prefix: p.Masked(), site: name})
		}
		for _, u := range c.Users {
			if other, ok := s.byUser[u]; ok {
				return nil, fmt.Errorf("sites: user %s is at %s and %s", u, other, name)
			}
			s.byUser[u] = name
		}
		s.sites[name] = st
	}
	// The longest subnet wins; equal subnets sort by site name, so that
	// the result does not change between starts.
	sort.Slice(s.prefixes, func(i, j int) bool {
		a, b := s.prefixes[i], s.prefixes[j]
		if a.prefix.Bits() != b.prefix.Bits() {
			return a.prefix.Bits() > b.prefix.Bits()
		}
		return a.site < b.site
	})
	return s, nil
}

// codecNames are the names of Config.Codecs.
var codecNames = map[string]media.Codec{
	"pcmu": media.CodecPCMU, "pcma": media.CodecPCMA, "g722": media.CodecG722,
	"opus": media.CodecOpus, "gsm": media.CodecGSM,
}

// Site returns the site of a phone: the site that lists the user, else
// the site with the longest subnet that has the address. "" for the
// main site.
//
//   - user: the SIP user; empty if not known.
//   - addr: the address that the phone sends from.
func (s *Set) Site(user string, addr netip.Addr) string {
	if s == nil {
		return ""
	}
	if name, ok := s.byUser[user]; ok && user != "" {
		return name
	}
	addr = addr.Unmap()
	for _, p := range s.prefixes {
		if p.prefix.Contains(addr) {
			return p.site
		}
	}
	return ""
}

// Admit takes the bandwidth of one leg at a site. It tries the first
// offered format, then each codec of the site that is in offered, in
// the order of the site.
//
// The Grant is zero when the site has no limit: the leg then keeps all
// its codecs. Otherwise the leg must use Grant.Format and call
// Grant.Release when it ends.
//
//   - name: the site; "" for the main site.
//   - offered: the formats that the leg can use, in order of preference.
func (s *Set) Admit(name string, offered []media.Format) (module.Grant, error) {
	if s == nil || name == "" || len(offered) == 0 {
		return module.Grant{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.sites[name]
	if !ok {
		return module.Grant{}, nil
	}
	if st.cfg.Kbps == 0 {
		// No limit: count the leg for the metrics only.
		return s.takeLocked(st, offered[0], false), nil
	}
	limit := st.cfg.Kbps * 1000
	try := func(f media.Format) bool { return st.used+Cost(f) <= limit }
	if try(offered[0]) {
		return s.takeLocked(st, offered[0], true), nil
	}
	for _, mc := range st.codecs {
		i := slices.IndexFunc(offered, func(f media.Format) bool { return f.Codec == mc })
		if i >= 0 && try(offered[i]) {
			return s.takeLocked(st, offered[i], true), nil
		}
	}
	return module.Grant{}, ErrOverLimit
}

// takeLocked adds a leg to a site and returns its grant. s.mu is held.
//
//   - limited: the site has a limit, so the leg must keep the format.
func (s *Set) takeLocked(st *site, f media.Format, limited bool) module.Grant {
	cost := Cost(f)
	st.used += cost
	st.legs++
	var once sync.Once
	release := func() {
		once.Do(func() {
			s.mu.Lock()
			st.used -= cost
			st.legs--
			s.mu.Unlock()
		})
	}
	g := module.Grant{Release: release}
	if limited {
		g.Format = f
	}
	return g
}

// OverLimit returns the dial plan target of a site for a call that it
// has no bandwidth for; "" for none.
func (s *Set) OverLimit(name string) string {
	if s == nil {
		return ""
	}
	if st, ok := s.sites[name]; ok {
		return st.cfg.OverLimit
	}
	return ""
}

// Usage returns the state of each site, sorted by name.
func (s *Set) Usage() []Usage {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Usage, 0, len(s.sites))
	for _, st := range s.sites {
		out = append(out, Usage{Name: st.name, Kbps: (st.used + 999) / 1000, Limit: st.cfg.Kbps, Legs: st.legs})
	}
	slices.SortFunc(out, func(a, b Usage) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Overhead is the bytes that each packet adds to the payload: IPv4
// (20), UDP (8), RTP (12) and Ethernet with its frame check (18). These
// are the numbers that Cisco CAC uses for an Ethernet WAN.
const Overhead = 58

// payloadBits are the bit rates of the payload of each codec. Opus has
// a variable rate: 32 kbit/s is the most that a phone usually sends for
// voice.
var payloadBits = map[media.Codec]int{
	media.CodecPCMU: 64000, media.CodecPCMA: 64000, media.CodecClearmode: 64000,
	media.CodecG722: 64000, media.CodecGSM: 13200, media.CodecOpus: 32000,
}

// Cost returns the bandwidth of one direction of a leg in a format, in
// bit/s, with the headers of each packet. A packet time of 0 counts as
// 20 ms; an unknown codec counts as G.711.
//
//   - f: the format of the leg.
func Cost(f media.Format) int {
	ptime := f.Ptime
	if ptime <= 0 {
		ptime = 20 * time.Millisecond
	}
	bits, ok := payloadBits[f.Codec]
	if !ok {
		bits = 64000
	}
	packets := float64(time.Second) / float64(ptime)
	payload := float64(bits) / packets / 8 // bytes in one packet
	return int((payload+Overhead)*8*packets + 0.5)
}
